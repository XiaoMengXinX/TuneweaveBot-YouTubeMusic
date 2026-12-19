package main

import (
	"strings"

	"github.com/XiaoMengXinX/TuneweaveBot/pluginsdk"
)

type queueItem struct {
	VideoID                                string
	Title, LongBylineText, ShortBylineText textRuns
}

type watchTab struct {
	Endpoint struct{ BrowseEndpoint struct{ BrowseID string } }
	Content  struct {
		MusicQueueRenderer struct {
			Content struct {
				PlaylistPanelRenderer struct {
					Contents []struct{ PlaylistPanelVideoRenderer queueItem }
				}
			}
		}
	}
}

type nextResponse struct {
	Contents struct {
		SingleColumnMusicWatchNextResultsRenderer struct {
			TabbedRenderer struct {
				WatchNextTabbedResultsRenderer struct {
					Tabs []struct{ TabRenderer watchTab }
				}
			}
		}
	}
}

type lyricsResponse struct {
	Contents struct {
		SectionListRenderer struct {
			Contents []struct {
				MusicDescriptionShelfRenderer struct{ Description textRuns }
			}
		}
	}
}

func (p *provider) Lyrics(c *pluginsdk.Context, ref pluginsdk.Ref) (*pluginsdk.Lyric, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	var next nextResponse
	if err := p.post("next", map[string]any{"videoId": ref.ID}, &next); err != nil {
		return nil, err
	}
	var browseID string
	var song pluginsdk.TrackSummary
	for _, entry := range next.Contents.SingleColumnMusicWatchNextResultsRenderer.TabbedRenderer.WatchNextTabbedResultsRenderer.Tabs {
		tab := entry.TabRenderer
		if id := tab.Endpoint.BrowseEndpoint.BrowseID; strings.HasPrefix(id, "MPLYt") {
			browseID = id
		}
		for _, row := range tab.Content.MusicQueueRenderer.Content.PlaylistPanelRenderer.Contents {
			item := row.PlaylistPanelVideoRenderer
			if item.VideoID == ref.ID {
				song.Title = item.Title.text()
				item.LongBylineText.credits(&song)
				if len(song.Artists) == 0 {
					item.ShortBylineText.credits(&song)
				}
				break
			}
		}
	}
	missing := pluginsdk.Fail(pluginsdk.CodeNotFound, "YouTube Music未提供歌词")
	if browseID == "" {
		return nil, missing
	}
	var data lyricsResponse
	if err := p.post("browse", map[string]any{"browseId": browseID}, &data); err != nil {
		return nil, err
	}
	for _, section := range data.Contents.SectionListRenderer.Contents {
		text := section.MusicDescriptionShelfRenderer.Description.text()
		if text == "" {
			continue
		}
		if song.Title == "" {
			meta, err := p.Metadata(c, ref)
			if err != nil {
				return nil, err
			}
			song = *meta
		}
		return &pluginsdk.Lyric{LRC: text, Title: song.Title, Artists: song.Artists, Album: song.Album}, nil
	}
	return nil, missing
}
