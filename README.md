# TuneweaveBot YouTube Music插件

访客可以搜索、点播公开歌曲和获取歌词。与 [Spotify插件](https://github.com/XiaoMengXinX/TuneweaveBot-Spotify) 一起启用时，还能在Spotify未登录时提供备用音源。

## 安装

在 [TuneweaveBot](https://github.com/XiaoMengXinX/TuneweaveBot) 管理面板的插件页粘贴以下地址：

```text
https://github.com/XiaoMengXinX/TuneweaveBot-YouTubeMusic/releases/latest/download/youtubemusic.wasm.gz
```

也可从 [Releases](https://github.com/XiaoMengXinX/TuneweaveBot-YouTubeMusic/releases) 下载压缩包，放入 `plugins/` 后发送 `/reload`。管理员可用 `/checkupdate` 检查更新。

## 使用

直接发送YouTube Music单曲链接即可点歌。从Bot `v1.0.0-beta.19` 起，普通YouTube链接仅在视频分类为音乐时自动点歌。也可以用 `/ytmusic <链接>` 主动点播。

| 命令 | 用途 |
| --- | --- |
| `/ytmusic 春日影` | 按歌名点歌，也可填写视频ID |
| `/search ytm 雑踏、僕らの街` | 搜索并选歌 |
| `/lyric ytm 聿日箋秋` | 获取歌词 |

## 歌名语言

默认用简体中文搜索，点歌时根据歌名和艺人名选择显示语言。已有固定语言配置时，改为以下设置即可启用自动选择。

```toml
[plugins.youtubemusic]
language = "auto"
```

也可指定 `zh-CN`、`zh-TW`、`ja`、`ko` 或 `en`。修改后发送 `/reload`，已缓存的音频保留原标签。

## 提取并提交Cookie

需要登录时，管理员私聊发送 `/login ytm token`，用已登录的 `music.youtube.com` 请求中的单行Cookie回复登录提示。也可在面板提交。

如果使用 `cookies.txt`，请按 [yt-dlp官方教程](https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies) 导出Netscape格式的YouTube条目，粘贴时保留换行和制表符。仅限 `www.youtube.com` 的条目不能用于音乐站。

Cookie可以登录账号，请妥善保管。插件会保存Google下发的会话更新，失效后请重新登录。`/logout ytm` 会退出共享账号。登录后仍受地区和播放权限限制。

## 来源与许可

部分移植自 [liuran001/MusicBot-Go](https://github.com/liuran001/MusicBot-Go/tree/05df3b4755595b52a07d4e4b4a99af12dae51718/plugins/youtubemusic)，参考 [yt-dlp](https://github.com/yt-dlp/yt-dlp) 和 [EJS](https://github.com/yt-dlp/ejs)（Unlicense）。本插件采用 [GPL-3.0](LICENSE)。请遵守[YouTube开发者政策](https://developers.google.com/youtube/terms/developer-policies)，仅下载获授权的内容。
