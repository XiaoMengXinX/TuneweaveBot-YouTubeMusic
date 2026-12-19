# TuneweaveBot YouTube Music插件

独立的Go WASM插件，使用TuneweaveBot的pluginsdk ABI v2。插件名为`youtubemusic`，短代码为`ytm`。

## 使用

| 命令 | 用途 |
| --- | --- |
| `/ytmusic Monkeys Spinning Monkeys` | 搜索并选择第一首歌 |
| `/ytmusic https://music.youtube.com/watch?v=NPdgPZ0u3zQ` | 按单曲链接点歌 |
| `/search ytm 关键词` | 查看搜索结果 |
| `/lyric ytm lYBUbBu4W08` | 获取纯文本歌词 |
| `/login ytm` 或 `/login ytm token` | 通过宿主提交Cookie |

匹配器识别YouTube Music和YouTube的watch、shorts、embed、v链接、youtu.be短链、11位videoId及带有`ytm:`等前缀的单曲引用。watch链接带有list参数时仍按单曲处理。SDK的Match没有群聊上下文，普通YouTube链接和裸ID也会参与匹配。

搜索使用Songs筛选，按videoId去重并通过continuation翻页。接口只提供游标，`total`表示当前已读页面中确认的歌曲数。歌词来自next的歌词页和browse的正文，按原文写入SDK的`LRC`字段。

## 配置与登录

宿主配置示例

```toml
[plugins.youtubemusic]
enabled = true
cookie = ""
timeout = 20
```

Cookie为空时使用访客模式。`timeout`是单次API请求的超时秒数，代理由宿主管理。只在可信的私密会话或管理面板提交有权使用的Cookie。输入单行Cookie值，可带`Cookie:`前缀。Cookie只随发往`https://music.youtube.com`的API请求发送，插件禁止跟随重定向。

插件根据服务端的登录标志验证候选Cookie。验证成功后，宿主通过`Apply`广播凭据并将它写入插件KV，再根据`Persist`更新配置中的`cookie`。验证失败或无法确认登录状态时保留原凭据。新实例优先读取宿主传入的`credential`，其次读取配置，配置为空时读取KV。请保护宿主配置和数据库。

## 音频与权限

插件通过YouTube Music网页使用的InnerTube接口查询元数据和播放状态。接口可能随网页更新而变化。仅在平台允许且已取得相应下载授权时使用下载功能，参见[YouTube API Services开发者政策](https://developers.google.com/youtube/terms/developer-policies)。

`Resolve`只接收播放状态为`OK`的未加密HTTPS音频直链，优先选择M4A，同类按bitrate选择。可用的WebM和MP3作为备选。插件将原始URL填入`Track.AudioURL`，由宿主下载。M4A和MP3写入标签，WebM保留原文件。宿主下载器根据HEAD响应判断是否使用HTTP Range。当前SDK没有指定单段长度的配置。

登录状态不能证明某首歌可下载。遇到登录验证、播放许可限制或只有受保护的流时，插件保留可用的歌曲信息并返回`NoAudio`。若平台要求登录且未返回元数据，插件返回`auth_required`。

## 构建与测试

使用Go 1.26或更高版本。`go.mod`通过`replace`引用相邻主仓库的`../TuneweaveBot/pluginsdk`。在插件目录执行

```sh
go test ./...
./build.sh
```

测试使用pluginsdk的模拟宿主和虚构Cookie，可离线运行。脚本生成`dist/youtubemusic.wasm`、`dist/youtubemusic.wasm.gz`和`dist/version.json`。宿主只需加载一个版本的插件文件。可设置`RELEASE_URL`注入压缩包与版本文件的更新地址。

## 来源与许可

本项目移植自[liuran001/MusicBot-Go的YouTube Music插件](https://github.com/liuran001/MusicBot-Go/tree/05df3b4755595b52a07d4e4b4a99af12dae51718/plugins/youtubemusic)，原作者及贡献者见[上游项目](https://github.com/liuran001/MusicBot-Go)。2026年12月19日移植时，按TuneweaveBot的pluginsdk改写了注册、匹配、InnerTube请求、搜索分页、歌词解析、Cookie验证和音频交付。项目沿用[GPL-3.0](LICENSE)。
