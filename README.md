# xsbot-core

单账号、轻量的 Go QQ Bot Core。通过一条 OneBot 11 通用正向 WebSocket 连接独立运行的协议端；业务由可信 Go 插件实现。

Core 包含严格消息解析、Rule 路由、按会话保序的有界调度、按需一层引用补取、媒体资源管理、插件生命周期、HTTPS 管理页和日志。

## 开源范围

本仓库发布 Core 生产源码、构建所需的嵌入资源、插件 SDK、构建文件及依赖、使用说明和许可证。业务插件独立维护，其中 xsbot-assistant 已开源。示例插件、Core 的测试及夹具、维护脚本、真实协议样本和验收记录留在项目维护环境。运行配置、Rule、凭据、日志和业务数据由部署者自行管理。 [xsbot-assistant 公开仓库](https://github.com/ZhenForest/xsbot-assistant)

QQ 和 NapCat 需独立取得和运行。公开 SDK 的表情名称只取协议上报值，名称缺失时保留数字 ID。离线表情名称表不随仓库分发。

## 构建

在 Linux 上构建，使用 **Go 1.27.3、C 编译器（如 GCC）和 `CGO_ENABLED=1`**。Go 依赖已包含在 `vendor/` 中。

```sh
CGO_ENABLED=1 go build -mod=vendor -trimpath -o build/bot-core ./cmd/bot-core
```

模块路径：`github.com/ZhenForest/xsbot-core`；公开接口见 [sdk/types.go](sdk/types.go)、[sdk/configuration.go](sdk/configuration.go) 和 [sdk/documents.go](sdk/documents.go)。

## 运行

```sh
./build/bot-core run --dir ./run
```

第一次运行会生成 `run/config.yaml` 占位模板后退出。填写你自己的 OneBot WS 根地址、Token、浏览器访问 IP 等必要字段，再执行：

```sh
./build/bot-core check-config --dir ./run
./build/bot-core run --dir ./run
```

协议端需独立安装、登录和启动。同一条通用 WS 同时处理 API 与事件，不需要另建 HTTP API 连接。不要把 Token 放入 URL。

首次正常启动会在终端输出临时管理密码；通过配置 IP 和端口访问 HTTPS 页面，核对自签名证书并修改临时密码。Web 按地址族监听所有接口，`public_ip` 用于证书而非绑定白名单；由部署者控制管理入口的网络访问。

新发现插件默认登记为空 Rule，不开放任何会话。Rule 和业务配置由使用者自行管理。运行配置、认证、证书、日志和插件数据只放在运行目录，不提交到源码仓库。

### 管理页与状态

登录后可在「运行状态」查看 Core、OneBot、正式配置和插件初始化结果。点击「刷新状态」获取新快照。OneBot 已连接只说明 WebSocket 已建立，QQ 是否在线需另行确认。插件已初始化只说明启动回调成功，实际投递仍取决于规则、权限和运行期状态。

管理页按导航切换。插件列表、规则和日志首次查看时加载，切换页面不会自动刷新日志快照。

在「插件管理」中打开配置后，可在基本配置、数值参数、插件自定义分区、列表和管理操作之间切换。可用分区由插件字段决定。切换分区会保留草稿，保存时一起提交全部配置项。包含短文本字段的列表支持筛选，展开条目时才生成表单。电脑端用侧栏切换，手机端用下拉框切换。返回列表后可继续配置，点击「重新读取」可获取最新版本。管理操作使用已保存的配置。若保存成功后回读失败，请重新打开「配置」。

编辑 Core 时，保存草稿和更新正式配置都要核对修订。若其他标签页改过草稿，请先保留自己的编辑内容，再刷新核对。更新正式配置后重启 Core 生效。规则仍通过独立的预览和确认流程整体更新。

## 插件与边界

插件导出 Descriptor 和 New，使用 SDK 的 Init／Deliver／Close 生命周期与 Host 接口。Deliver 应快速接收至自己的有界队列，长任务响应 context 取消。

插件与 Core 同进程运行，是可信代码，不提供安全沙箱或热卸载。Core 与 `.so` 必须使用匹配的 Go 工具链、SDK／共享源码、依赖、CGO 和构建标志；模块路径或共享包改变后应匹配重建。

当前处理好友私聊和普通群聊；发送结果只表示协议端报告成功。正常发送在媒体准备后等待 1 秒，取消或超时会提前结束等待。用 `errors.As` 取得 `*sdk.Error`。超时或取消时，`NotSubmitted=true` 表示尚未尝试写入 OneBot，媒体准备可能已发生。写入开始后超时或断线仍可能已经执行，Core 不自动补发。SDK 表情方法只使用协议上报名称，名称缺失时保留 ID。

## 发送文件

调用 `Host.Send` 时，文件必须独占一条消息。使用 `sdk.File` 段并填写 `sdk.FileSource`，用 `sdk.ValidFileName` 校验展示名。文件内容从 `URL`、`Path`、`Bytes` 中选一种，空文件不可发送。图文和多个文件需分次发送，逐次检查发送结果。SDK API 仍为 1，升级时请使用相同的源码和构建参数重建 Core 与所有原生插件。

## HTML 转 PNG

插件调用 `host.RenderHTML(ctx, sdk.RenderRequest{HTML: html, Assets: assets, Width: 540, Scale: 2})` 获取一张 PNG 的字节。调用期间输入保持只读。`Assets` 以相对路径为键，例如 `css/main.css`。页面加载本次请求提供的静态资源，不能访问外部网络或本地文件。异步页面可把 `window.xsbotReady` 设为 Promise，完成排版后兑现。模板脚本应由可信插件提供，用户输入按数据处理。

宽度单位为 CSS 像素。最终图片上限为 1080 × 8192 像素，同时受单资源字节上限约束。页面过大时返回错误。浏览器全局串行复用，独立页面上下文，最多排队 8 项，单次执行最长 10 秒，空闲 300 秒退出。

需要此能力时，另行安装 [Chrome Headless Shell](https://developer.chrome.com/docs/automation-and-testing/headless-chrome-shell) 到 `/opt/chrome-headless-shell/chrome-headless-shell`，保留配套资源，准备中文字体，确保运行用户能启用浏览器沙箱。缺少浏览器时仅渲染调用不可用。本次 SDK 新增 Host 方法，须用相同源码和工具链重建 Core 和原生插件，模拟 Host 也要适配。

## 可选 SDK 能力

- 实现 `sdk.QuotedMessageConsumer` 并返回 `NeedsQuotedMessage() == true`，可在 Rule 匹配和权限通过后取得当前消息的直接引用正文。最多补取一层，整条消息共享 5 秒期限、全局 4 路查询；失败通过 `QuoteStatus` 表达，原消息仍可投递。引用正文不参与 Rule 匹配，不递归展开或下载媒体。
- 同会话在 Core 投递前保序，跨会话可并行；Core 准入上限为全局 128 条、每会话 16 条、32 个活跃会话及 16 MiB 估算内容预算。超限拒绝新消息。插件仍需管理自己的业务队列。
- `sdk.Configurable`／`sdk.ConfigurationActions` 提供插件声明的配置表单和管理操作。配置读取／保存期限 180 秒，管理操作期限 660 秒；插件须响应更早的取消和关闭期限。
- `sdk.DocumentEditable` 独立提供文本／JSON 文档编辑。插件声明选择字段、比较修订并校验、持久化正文；Core 不编辑任意路径，不解析业务 JSON。文档最多 8 MiB，选择参数最多 16 KiB，全局两路请求，操作期限 180 秒。冲突保留编辑草稿，需重新读取核对。

### 选择控件与列表摘要

可在常规字段中使用 `select`、`multiselect`、`date`、`time`、`datetime`、`date_list`、`time_list`、`switch` 或 `readonly`。列表式日期、时间及多选值保存为逗号分隔的字符串，开关保存为布尔值。列表的前三个字段中有开关时可按状态筛选，行内切换后点击「保存并生效」。

普通字段的 `Fields` 可附加控件选项。下例让用户从两种频率中选择。

```go
sdk.ConfigurationField{
    Key: "frequency", Label: "频率", Kind: "select",
    Fields: []sdk.ConfigurationField{
        {Kind: "default", Label: "daily"},
        {Kind: "option", Key: "daily", Label: "每天"},
        {Kind: "option", Key: "weekly", Label: "每周"},
    },
}
```

- `when` 的 Key 为同行字段名，Label 为逗号分隔的可见条件值。隐藏字段仍会提交，插件应校验和清理无关值。
- `role` 的 Label 可选 `title`、`subtitle` 和 `wide`，用于短字段标题、只读摘要和通栏显示。请避免展示敏感信息。
- `range` 的 Key、Label、Hint 对应最小值、最大值和步长。多选可用 `preset` 指定一组逗号分隔的值及按钮文字。
- `preview` 用于只读输出，Key 为以 `preview_` 开头的管理动作 ID，Label 为按钮文字。预览提交当前行草稿和修订，插件应仅计算结果，避免修改配置或产生外部操作。

### 为配置表单增加独立分区

在 `Configuration.Fields` 顶层声明 `Kind: "panel"`，将普通字段放入该分区的 `Fields`。分区按声明顺序显示在自动生成的基本配置、数值参数之后，列表之前。

```go
sdk.ConfigurationField{
    Key: "history", Label: "历史记录", Kind: "panel",
    Fields: []sdk.ConfigurationField{
        {Key: "enabled", Label: "保留记录", Kind: "checkbox"},
        {Key: "minutes", Label: "保留时间（分钟）", Kind: "number"},
    },
}
```

上例对应的 `Configuration.Values` 字符串为 `{"history":{"enabled":true,"minutes":60}}`。每个分区必须对应一个 JSON 对象。子字段支持 `text`、`password`、`textarea`、`number` 和 `checkbox`，不支持嵌套列表或分区。插件返回表单前须清空密码，Core 也会对分区内的密码字段脱敏。插件负责校验并保存整个配置对象。

使用自定义分区时，请更新 Core 并刷新管理页。未声明分区的插件沿用原布局。

SDK API 仍为 1。升级涉及共享包时，须用同一份公开模块源码及匹配的构建设置重建 Core 与全部原生插件。更新内容见 [CHANGELOG.md](CHANGELOG.md)。

## 许可证与协议参考

项目自有代码采用 [Apache-2.0](LICENSE)，第三方依赖保留各自许可证，见 [第三方声明](THIRD_PARTY_NOTICES.md)。

协议参考见 [OneBot 11](https://github.com/botuniverse/onebot-11) 和 [NapCat 文档](https://napneko.icu/)。
