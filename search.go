package main

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

const songsFilter = "EgWKAQIIAWoMEAMQBBAJEAoQBRAV"

// 视频的专辑栏可能显示观看次数。
var playCount = regexp.MustCompile(`^(?:[0-9].*(?: views?| plays|次观看|次觀看|次播放|次收听|次收聽|回視聴|回再生)|조회수 [0-9].*회)$`)

type textRuns struct {
	SimpleText string
	Runs       []struct {
		Text               string
		NavigationEndpoint struct {
			WatchEndpoint  struct{ VideoID string }
			BrowseEndpoint struct{ BrowseID string }
		}
	}
}

func (r textRuns) text() string {
	if r.SimpleText != "" {
		return strings.TrimSpace(r.SimpleText)
	}
	var b strings.Builder
	for _, run := range r.Runs {
		b.WriteString(run.Text)
	}
	return strings.TrimSpace(b.String())
}

func (r textRuns) credits(song *pluginsdk.TrackSummary) {
	// 有类型前缀时，首个频道链接所在的字段才是艺人栏。
	artistField, field := 0, 0
	for _, run := range r.Runs {
		if strings.HasPrefix(run.NavigationEndpoint.BrowseEndpoint.BrowseID, "UC") {
			artistField = field
			break
		}
		field += strings.Count(run.Text, "•")
	}
	field = 0
	for _, run := range r.Runs {
		id := run.NavigationEndpoint.BrowseEndpoint.BrowseID
		name, _, _ := strings.Cut(run.Text, "•")
		name = strings.TrimSpace(name)
		if strings.HasPrefix(id, "MPRE") {
			song.Album = name
		} else if field == artistField && name != "" {
			// 无链接的署名通常单独成段，连接词带分隔空白。
			if strings.HasPrefix(id, "UC") || (name == run.Text && !strings.Contains(",、&和與및と", name) && name != "and") {
				song.Artists = append(song.Artists, name)
			}
		}
		field += strings.Count(run.Text, "•")
	}
	fields := strings.Split(r.text(), "•")
	if artistField < len(fields) {
		fields = fields[artistField:]
	}
	if len(song.Artists) == 0 {
		if artist := strings.TrimSpace(fields[0]); artist != "" {
			song.Artists = []string{artist}
		}
	}
	if len(fields) > 1 {
		if ms := durationMS(strings.TrimSpace(fields[len(fields)-1])); ms > 0 {
			song.DurationMS = ms
			fields = fields[:len(fields)-1]
		}
		if len(fields) > 1 && song.Album == "" {
			album := strings.TrimSpace(fields[1])
			if !playCount.MatchString(album) {
				song.Album = album
			}
		}
	}
}

func durationMS(s string) int {
	parts := strings.Split(s, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0
	}
	seconds := 0
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || i > 0 && n >= 60 {
			return 0
		}
		seconds = seconds*60 + n
	}
	return seconds * 1000
}

type listItem struct {
	PlaylistItemData struct{ VideoID string }
	FlexColumns      []struct {
		MusicResponsiveListItemFlexColumnRenderer struct{ Text textRuns }
	}
}

func (item listItem) summary() (pluginsdk.TrackSummary, bool) {
	if len(item.FlexColumns) == 0 {
		return pluginsdk.TrackSummary{}, false
	}
	title := item.FlexColumns[0].MusicResponsiveListItemFlexColumnRenderer.Text
	id := item.PlaylistItemData.VideoID
	if len(title.Runs) > 0 {
		id = cmp.Or(id, title.Runs[0].NavigationEndpoint.WatchEndpoint.VideoID)
	}
	song := pluginsdk.TrackSummary{Ref: songRef(id), Title: title.text()}
	if !videoID.MatchString(id) || song.Title == "" {
		return pluginsdk.TrackSummary{}, false
	}
	if len(item.FlexColumns) > 1 {
		item.FlexColumns[1].MusicResponsiveListItemFlexColumnRenderer.Text.credits(&song)
	}
	return song, true
}

type shelf struct {
	Contents      []struct{ MusicResponsiveListItemRenderer listItem }
	Continuations []struct{ NextContinuationData struct{ Continuation string } }
}

type searchResponse struct {
	loginResponse
	Contents struct {
		TabbedSearchResultsRenderer struct {
			Tabs []struct {
				TabRenderer struct {
					Content struct {
						SectionListRenderer struct {
							Contents []struct{ MusicShelfRenderer *shelf }
						}
					}
				}
			}
		}
	}
	ContinuationContents struct{ MusicShelfContinuation *shelf }
}

func (r *searchResponse) songs() *shelf {
	if s := r.ContinuationContents.MusicShelfContinuation; s != nil {
		return s
	}
	for _, tab := range r.Contents.TabbedSearchResultsRenderer.Tabs {
		for _, section := range tab.TabRenderer.Content.SectionListRenderer.Contents {
			if section.MusicShelfRenderer != nil {
				return section.MusicShelfRenderer
			}
		}
	}
	return nil
}

func (p *provider) Search(c *pluginsdk.Context, keyword string, limit, offset int) ([]pluginsdk.TrackSummary, int, error) {
	return p.SearchLocale(c, keyword, limit, offset, "")
}

func (p *provider) SearchLocale(_ *pluginsdk.Context, keyword string, limit, offset int, locale string) ([]pluginsdk.TrackSummary, int, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || limit <= 0 || offset < 0 {
		return nil, 0, pluginsdk.Fail(pluginsdk.CodeInvalidRequest, "无效的YouTube Music搜索参数")
	}
	payload := map[string]any{"query": keyword, "params": songsFilter}
	var items []pluginsdk.TrackSummary
	seen := map[string]bool{}
	cursors := map[string]bool{}
	for {
		var page searchResponse
		if err := p.postLocale("search", payload, locale, &page); err != nil {
			return nil, 0, err
		}
		songs := page.songs()
		if songs == nil {
			break
		}
		for _, row := range songs.Contents {
			song, ok := row.MusicResponsiveListItemRenderer.summary()
			if !ok || seen[song.ID] {
				continue
			}
			seen[song.ID] = true
			if len(seen) > offset && len(items) < limit {
				items = append(items, song)
			}
		}
		if len(items) == limit || len(songs.Continuations) == 0 {
			break
		}
		token := songs.Continuations[0].NextContinuationData.Continuation
		if token == "" || cursors[token] {
			break
		}
		cursors[token] = true
		payload = map[string]any{"continuation": token}
	}
	return items, len(seen), nil
}
