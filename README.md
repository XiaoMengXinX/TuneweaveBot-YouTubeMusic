# TuneweaveBot YouTube Music插件

独立的Go WASM插件，使用TuneweaveBot的pluginsdk ABI v2。插件名为`youtubemusic`，短代码为`ytm`。

## 安装与更新

使用支持ABI v2的[TuneweaveBot](https://github.com/XiaoMengXinX/TuneweaveBot/releases)。在管理面板的插件页粘贴以下地址。安装成功后，Bot会等待当前任务完成并自动重载。

```text
https://github.com/XiaoMengXinX/TuneweaveBot-YouTubeMusic/releases/latest/download/youtubemusic.wasm.gz
```

发布版通过[version.json](https://github.com/XiaoMengXinX/TuneweaveBot-YouTubeMusic/releases/latest/download/version.json)检查更新。管理员可在面板中更新，也可以在私聊中发送 `/checkupdate`。需要回退时，从[历史版本](https://github.com/XiaoMengXinX/TuneweaveBot-YouTubeMusic/releases)下载对应的压缩包。

## 使用

| 命令 | 用途 |
| --- | --- |
| `/ytmusic Monkeys Spinning Monkeys` | 搜索并选择第一首歌 |
| `/ytmusic https://music.youtube.com/watch?v=NPdgPZ0u3zQ` | 按单曲链接点歌 |
| `/search ytm 关键词` | 查看搜索结果 |
| `/lyric ytm lYBUbBu4W08` | 获取纯文本歌词 |
| `/login ytm`、`/login ytm token` | 提交Cookie |
| `/logout ytm` | 清除Bot上所有用户共享的YouTube Music登录会话 |

匹配器识别YouTube Music和YouTube的watch、shorts、embed、v链接、youtu.be短链、11位videoId及带有`ytm:`等前缀的单曲引用。watch链接带有list参数时仍按单曲处理。在支持 `AutomaticMatcher` 的宿主上，普通消息中的YouTube Music单曲链接可直接点歌。收到其他YouTube链接时，插件匿名查询公开播放器，只对分类为 `Music` 的视频自动点歌。分类缺失或查询失败时静默跳过。主动发送 `/ytmusic <链接>` 时可直接尝试解析，能否播放仍由平台决定。使用裸ID时，发送 `/ytmusic <videoId>` 或 `/music ytm <videoId>`。宿主会跳过普通聊天消息中的裸ID。

搜索使用Songs筛选，按videoId去重并通过continuation翻页。接口只提供游标，`total`表示当前已读页面中确认的歌曲数。歌词来自next的歌词页和browse的正文，按原文写入SDK的`LRC`字段。

## 配置与登录

宿主配置示例

```toml
[plugins.youtubemusic]
enabled = true
language = "auto"
timeout = 20
```

`language`默认为`auto`。搜索和播放队列使用简体中文。点歌时，插件按队列歌名中的假名、韩文、汉字、英文字母依次判断播放器语言。歌名含汉字但没有假名或韩文时，还会参考艺人名中的假名和韩文。无法判断时沿用简体中文。仅凭英文译名无法推断歌曲的原始语言。

也可以指定`zh-CN`、`zh-TW`、`ja`、`ko`或`en`等固定语言。宿主在同曲匹配时指定的语言优先。已有配置会保留原值，启用自动选择请改为`language = "auto"`并执行 `/reload`。已缓存的音频和标签不会自动更新。

未登录时，插件以访客身份搜索和播放公开歌曲。使用TuneweaveBot `v1.0.0-beta.14`及以上版本时，默认开启登录检查、关闭登录提醒。可在插件段设置`auth_notify = true`开启提醒。`timeout`是单次API请求的超时秒数，代理由宿主管理。

### 提取并提交Cookie

导出方法见[yt-dlp官方Wiki的YouTube Cookie导出教程](https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies)。只需使用浏览器，无需安装yt-dlp。

1. 用浏览器的隐私窗口登录YouTube，确保只打开一个隐私标签页。
2. 在同一标签页打开[YouTube的robots.txt](https://www.youtube.com/robots.txt)。用[yt-dlp FAQ推荐的浏览器扩展](https://github.com/yt-dlp/yt-dlp/wiki/FAQ#how-do-i-pass-cookies-to-yt-dlp)仅导出`youtube.com`的Cookie，保存为Netscape格式的`cookies.txt`。导出后关闭隐私窗口，避免浏览器继续轮换该会话的Cookie。
3. 管理员在管理面板选择YouTube Music登录，粘贴文件中的YouTube条目，保留换行和制表符。也可以私聊Bot发送 `/login ytm token`，再用同样的文本**回复Bot的登录提示消息**。

插件接受适用于`music.youtube.com`的条目，包括允许子域的`.youtube.com`条目。仅限`www.youtube.com`的条目会被跳过。也可以直接从已登录的`music.youtube.com`请求中复制单行Cookie，允许带 `Cookie:` 前缀。Cookie可用于登录账号，请妥善保管导出文件。

### 凭据保存与续期

插件只保留登录和会话字段，按域名、路径和有效期筛选Netscape条目。需要保存作用域或有效期时，凭据沿用Netscape格式。插件根据服务端的登录标志验证新Cookie，验证成功后才替换共享凭据。

从TuneweaveBot `v1.0.0-beta.15`起，登录和续期只更新SQLite中的插件KV。宿主仅在数据库中缺少凭据键时导入旧配置的`cookie`。确认登录有效后可删除配置中的旧值。管理员私聊发送 `/logout ytm` 后，数据库保留空值，重启时仍使用访客模式。

插件仅向 `https://music.youtube.com` 发送Cookie，禁止跟随重定向。插件使用当前时间、音乐站Origin和可用的SAPISID、第一方或第三方会话Cookie生成认证头。没有SAPISID时，可使用第三方会话Cookie补充。

常驻实例、临时实例及重启后的实例优先读取插件KV。服务端删除最后一个会话字段时，KV保留空值。已确认失效的Cookie仅用于复查，其他请求改用访客身份。普通HTTP 403不改变登录状态。

登录检查通过后，若根路径含`LOGIN_INFO`，插件会用适用于根路径的Cookie访问音乐站首页，接收Google下发的会话更新。首页请求失败时保留API验证结果。音乐站API和首页响应中的`Set-Cookie`按域名、路径、有效期和删除属性合并。插件使用发起请求时的KV快照执行CAS，更新只写入KV。支持`kv.cas_many`的宿主同时校验凭据和过期标记，丢弃并发请求中已过时的检查结果。Google决定何时轮换或撤销会话，已撤销的会话需要重新登录。请保护宿主配置和数据库。

## 备用音源

宿主可将其他 provider 的 `auth_fallback` 指向本插件。未登录时，插件仍提供搜索和按歌名、艺人、时长匹配所需的元数据；只有播放接口提供可用音频，宿主才会按本插件来源上传和缓存。

宿主先按插件默认语言搜索，再根据歌名和艺人名选择繁体中文、日语或韩语复核，最后尝试英语。宿主复用默认语言下已查询过的搜索结果，匹配成功即停止搜索。搜索页省略署名或重制年份时，`provider.release` 匿名读取YouTube公开播放器中的英文自动生成发行说明，提供歌名、艺人、时长、发行日期和缩略图。普通视频简介不作为发行信息。

## 音频与权限

插件先从 `next` 播放队列读取相同videoId的歌名、艺人和专辑。自动选择日语、韩语或英语时优先使用播放器返回的标题，缺失时保留完整队列标题。简体中文和固定语言模式优先使用队列标题。封面和时长优先取自播放器。Bot展示、文件名和音频标签使用同一份歌曲信息。

插件用选定的语言查询音乐站的`player`。音乐站要求重载且没有播放许可限制，或已允许播放但所有候选的媒体探测失败时，插件从`www.youtube.com`播放页读取公开上下文，依次尝试Samsung TV、VISIONOS、ANDROID、IOS、旧版TV和WEB，最后检查播放页初始响应。每个客户端都要通过videoId、播放状态、格式及地址检查。公开请求不携带Cookie、Authorization或X-Origin，也禁止跟随重定向。上述请求和解析都在Go WASM中实现，宿主负责HTTP传输。接口可能随网页更新而变化。仅在平台允许且已取得相应下载授权时使用下载功能，参见[YouTube API Services开发者政策](https://developers.google.com/youtube/terms/developer-policies)。

登录后音乐站的播放器可能返回状态 `OK`，但音频格式只提供 `signatureCipher`。插件从 `https://www.youtube.com/iframe_api` 读取当前播放器版本，下载对应的 `base.js`，在纯 Go 的 `goja` 运行时中执行裁剪出的签名和 `n` 参数求解代码。裁剪只保留播放器初始化、URL 包装和相关辅助函数，结果按播放器版本缓存在插件KV；版本变化、缓存缺失或无法执行时重新生成。读取播放器脚本的请求不携带Cookie、Authorization或X-Origin。

`Resolve`解析 `signatureCipher`（以及旧格式的 `cipher`）中的地址、`s` 和 `sp`，求解签名并更新对应查询参数；地址包含 `n` 时也使用同一求解器转换。最终只接收未加密的 HTTPS `*.googlevideo.com` 音频直链，优先选择原始音轨和默认音轨，同类优先M4A，再按bitrate选择，可用的WebM和MP3作为备选。支持`media.probe`的宿主以下载器的网络策略向媒体服务器请求前64字节。探测禁止重定向，插件核对文件头和声明格式，失败时继续尝试其他候选。旧版ABI v2宿主跳过探测。插件将最终URL填入`Track.AudioURL`，由宿主下载。M4A和MP3写入标签，WebM保留原文件。宿主下载器根据HEAD响应判断是否使用HTTP Range。服务器拒绝HEAD时，支持Range探测的宿主会再请求首字节。

文件头探测通过后，媒体服务器仍可能拒绝完整下载。支持 `retry_resolve_data` 的宿主在下载返回HTTP 403且还有重试次数时，会把本次候选的标识交给插件重新解析一次。插件跳过已失败的直链和同一客户端、同一音轨的相同格式，优先尝试其他客户端，再尝试原客户端的其他格式。标识只在本次点歌中使用。

登录状态不能证明某首歌可下载。插件区分登录验证、年龄验证、地区限制、播放许可、DRM或加密保护、音频格式不支持以及播放器脚本解析失败。遇到这些情况时，有歌曲信息则保留并返回`NoAudio`及原因；播放器脚本请求限流返回`rate_limited`。若平台要求登录且未返回元数据，插件返回`auth_required`。

## 构建与测试

使用Go 1.27.5或更高版本。在插件仓库根目录执行 `./build.sh --check` 运行检查、测试并构建，直接执行 `./build.sh` 只构建。

独立构建和CI需要Git和上游仓库的网络访问权限。脚本直接从上游解析一次 `pluginsdk@latest`，在临时模块文件中锁定测试和打包所用的版本，保留仓库中的 `go.mod` 和 `go.sum`。同一标签再次构建时可能选中更新的SDK，可在 `dist/version.json` 的 `sdk` 字段查看实际版本。

使用本地SDK联调时，在尚无 `go.work` 的插件目录执行 `go work init . ../TuneweaveBot/pluginsdk`。脚本沿用当前工作区，本地SDK的版本标为 `workspace`。执行 `GOWORK=off ./build.sh --check` 可按CI的方式独立构建。

脚本生成 `dist/youtubemusic.wasm`、`dist/youtubemusic.wasm.gz` 和 `dist/version.json`。将压缩包复制到宿主配置的 `[plugins] dir` 目录后重载插件。同一目录内只保留一种格式。

`version.json` 记录版本号、构建时间、commit和压缩包的SHA-256。本地构建默认关闭在线更新。自行托管时，可将 `RELEASE_URL` 设为压缩包和版本文件所在目录的基址（末尾不加 `/`）。

测试使用模拟宿主、虚构Cookie和播放器脚本。将压缩包放到主仓库的 `dist/plugins/` 后，可在主仓库根目录运行 Cookie 登录的WASM集成检查。

```sh
TUNEWEAVE_TEST_YTM_WASM="$PWD/dist/plugins/youtubemusic.wasm.gz" \
  go test -race ./internal/plugin -run '^TestYouTube'
```

## 发布

插件独立维护版本号。日常修复和兼容性功能调整默认递增补丁号（Z），集中发布一组新功能时再递增次版本号（Y）。不兼容的ABI或配置变更递增主版本号（X）。

向 `main` 推送代码、向该分支提交PR或手动运行Plugin工作流时，GitHub Actions会运行检查和测试，并上传可供下载的构建产物。

发布稳定版时，更新并提交 `main.go` 中的 `pluginVersion`，再推送对应的 `vX.Y.Z` 标签。只有标签推送会触发发布。工作流将Latest更新地址写入插件，核对版本号、commit和压缩包的SHA-256后创建Release。补发旧版时，Latest仍指向最高稳定版本。

## 来源与许可

本项目部分移植自[liuran001/MusicBot-Go的YouTube Music插件](https://github.com/liuran001/MusicBot-Go/tree/05df3b4755595b52a07d4e4b4a99af12dae51718/plugins/youtubemusic)，原作者及贡献者见[上游项目](https://github.com/liuran001/MusicBot-Go)。初始移植按TuneweaveBot的pluginsdk改写了注册、匹配、InnerTube请求、搜索分页、歌词解析和音频交付；后续补充的Cookie会话登录、公开播放器回退和播放器脚本求解参考了[yt-dlp](https://github.com/yt-dlp/yt-dlp)（Unlicense）的[YouTube登录实现](https://github.com/yt-dlp/yt-dlp/blob/master/yt_dlp/extractor/youtube/_base.py)、[播放器实现](https://github.com/yt-dlp/yt-dlp/blob/master/yt_dlp/extractor/youtube/_video.py)及[EJS求解器](https://github.com/yt-dlp/ejs)（Unlicense）。

播放器脚本求解在插件内由纯Go的`goja`运行时执行，不依赖外部JS进程；构建和运行只需`go.mod`列出的Go依赖。上游MusicBot-Go采用GPL-3.0，本项目包含其部分移植代码，按[GPL-3.0](LICENSE)发布，其他Go依赖遵循各自许可证。
