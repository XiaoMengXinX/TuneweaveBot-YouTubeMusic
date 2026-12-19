package main

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

const songsFilter = "EgWKAQIIAWoMEAMQBBAJEAoQBRAV"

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
	for _, run := range r.Runs {
		name := strings.TrimSpace(run.Text)
		if name == "" {
			continue
		}
		id := run.NavigationEndpoint.BrowseEndpoint.BrowseID
		switch {
		case strings.HasPrefix(id, "UC"):
			song.Artists = append(song.Artists, name)
		case strings.HasPrefix(id, "MPRE"):
			song.Album = name
		}
	}
	// 有些结果只提供“艺人 • 专辑 • 时长”文本。
	fields := strings.Split(r.text(), "•")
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
			if !strings.HasSuffix(album, " views") && !strings.HasSuffix(album, " view") && !strings.HasSuffix(album, " plays") {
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

func (p *provider) Search(_ *pluginsdk.Context, keyword string, limit, offset int) ([]pluginsdk.TrackSummary, int, error) {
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
		if err := p.post("search", payload, &page); err != nil {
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
		if len(songs.Continuations) == 0 {
			break
		}
		token := songs.Continuations[0].NextContinuationData.Continuation
		if token == "" || cursors[token] {
			break
		}
		// API只给continuation。刚好取满时多看一条，以便宿主判断能否翻页。
		if len(seen)-offset > limit {
			break
		}
		cursors[token] = true
		payload = map[string]any{"continuation": token}
	}
	return items, len(seen), nil
}
