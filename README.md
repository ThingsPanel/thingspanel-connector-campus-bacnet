# ThingsPanel 园区 BACnet/IP 采集与授权控制连接器

通过 BACnet/IP 发现楼控设备，按已确认的对象点表采集当前值，并使用 ThingsPanel 绑定设备的凭据发布遥测。写入默认关闭；仅在接入点显式授权后，可对已绑定设备的白名单点执行 WriteProperty 和优先级释放。

## 支持范围

|功能|状态与边界|
|---|---|
|明确目标单播发现|支持 IPv4 地址或可解析为 IPv4 的主机名及 UDP 端口|
|局域网 Who-Is/I-Am|已实现显式子网广播目标；真实局域网设备兼容性待验证，不默认扫描全网|
|设备识别|核对 Device.Object_Identifier，重复实例来自不同地址时拒绝发现结果|
|点表采集|未分段 ReadProperty，读取 Present_Value；支持已实现的数值、枚举、布尔、对象标识等标量|
|平台绑定|SDK 查询服务接入绑定，通知触发刷新，发布前重新核对绑定、配置及凭据|
|遥测上报|MQTT 3.1.1 短连接，QoS1 等待 PUBACK，JSON 发布至 devices/telemetry|
|写入与控制|显式授权白名单 Present_Value、类型/范围和优先级后支持；默认关闭|
|COV、BBMD/FDT、MS/TP|不支持|
|路由/Forwarded-NPDU、分段、批量读|不支持|
|数组/复合属性、状态质量、离线队列|不支持|

软件和模拟测试不能替代现场点表核对、厂家兼容测试或 BACnet 认证；跨网段单播、广播、容器网络及正式平台安装须分别验证。

## 安装与运行

要求 Go 1.23 或更高版本。编译：

```sh
go build -o campus-bacnet .
```

由安装器或运行管理端提供运行身份，随后启动程序。可配置变量：

|变量|用途|
|---|---|
|CONNECTOR_SERVICE_IDENTIFIER|服务标识，使用 campus-bacnet|
|CONNECTOR_INSTANCE_ID|运行实例标识|
|CONNECTOR_LISTEN_ADDR|HTTP 回调与健康检查监听地址，默认 :9001|
|THINGSPANEL_BACKEND_URL|获授权的 ThingsPanel 后端地址|
|TP_PLUGIN_RUNTIME_TOKEN|托管运行身份；也可使用 SDK 支持的 token 文件变量|
|TP_MQTT_BROKER|当前仅支持 tcp://host:port|

程序提供 `/health`。目录内包含 Dockerfile 和 device-connector.yaml，connectorKey 为 campus-bacnet，HTTP 端口为 9001。构建镜像：

```sh
docker build -t localhost/campus-bacnet:0.1.0 .
```

清单中的镜像名为本地候选名称，不代表已有公开镜像或签名安装目录。容器使用非root用户和静态程序。仅采集模式不要求日志写盘；启用写入必须提供CONTROL_DEDUP_FILE所在独占持久可写卷。运行容器时必须按实际网络选择能到达设备的方式；容器局域网广播尚未验证。

## 服务接入配置

单播服务凭证示例：

```json
{
  "scope":"building-a",
  "local":"0.0.0.0:0",
  "targets":["192.0.2.20:47808"],
  "points":[
    {"name":"temperature","object_type":0,"object_instance":0}
  ]
}
```

`192.0.2.20` 为文档占位地址，点表仅说明结构，使用前必须换成厂商资料确认的对象。服务表单支持共同只读点表；发现时将其带入每台设备的 protocol_config。不同型号的对象映射不同时，应分别配置接入点或修改对应设备的绑定点表。

|字段|含义|
|---|---|
|scope|独立 BACnet 网络标识，必填；不同网络应使用不同值|
|local|本地 IPv4 地址及 UDP 端口；0.0.0.0:0 使用系统出口和临时端口；具体网卡地址必须属于运行主机|
|targets|明确发现目标数组，可使用 IPv4 或主机名，格式 host:port|
|broadcast|可选，经网络负责人确认的本地子网广播 IP:端口|
|points|可选共同点表，发现后作为绑定设备点表；采集要求非空|

targets 与 broadcast 至少提供一个；广播不会自动推断。发现响应窗口约 2 秒，域名解析时间另计。设备编号为 `scope:instance`，没有固定设备或自动生成的模拟 1001。

## 设备绑定与字段映射

发现后保留返回的 protocol_config。手工绑定使用同样结构：

```json
{
  "address":"192.0.2.20:47808",
  "instance":2001,
  "points":[
    {"name":"temperature","object_type":0,"object_instance":0}
  ]
}
```

|字段|约束|
|---|---|
|address|远端 host:port，必须可解析为 IPv4|
|instance|设备实例，必须显式填写，0 是合法实例，最大 4194302|
|points[].name|平台属性键，非空且同设备内唯一|
|points[].object_type|对象类型号，0–1023|
|points[].object_instance|对象实例号，0–4194303|

先核对指定 Device 对象身份，再逐点读取属性 85（Present_Value）。不推断单位、缩放、枚举含义或厂商私有对象；应由经核对的点表和平台物模型定义。任一点失败，本轮整台设备不上报，不会用常数替代失败读数。

平台绑定 voucher 必须包含设备 MQTT username，可选 password；运行身份仅用于平台查询，不替代设备凭据。按绑定设备发布普通 JSON，例如 `{"temperature":23.5}`，不采用旧协议 SDK 的 UUID/base64 上报格式。每轮约 10 秒加串行读取耗时，通知触发下一轮；通知不打断当前读取，发布前仍会再次复核权威绑定，删除或修改后的旧快照不会继续发布。

## 安全与部署边界

仅用于受控网络。BACnet/IP 和当前 tcp MQTT 通道不提供 TLS；不要直接暴露公网。HTTP 回调入口应由部署层限制为授权平台访问。运行身份和设备凭据应由管理端注入，不放入点表、镜像、日志或源码。

平台鉴权失败会停止采集进程，不匿名重试；绑定结构无效时整轮失败，不沿用旧缓存。所有设备请求有超时与取消机制。QoS1 PUBACK 表示 broker 已确认接收，不代表平台业务处理或数据库落库完成。当前没有离线队列或失败重发承诺。

## 限制与排障

|现象|检查方式|
|---|---|
|发现为空|确认目标 DNS/IPv4、端口、UDP 双向连通及设备支持 Who-Is；广播需同子网且网络允许；丢包时重新扫描|
|提示重复实例|检查同一发现范围内是否两台设备使用相同实例号，不静默保留第一台|
|发现后没有数值|检查 points 是否非空、对象类型/实例是否正确、设备是否支持 Present_Value 和未分段读取|
|身份校验失败|确认 address 对应的 Device 实例与 instance 一致；不能只更改对象点号绕过身份核对|
|平台查询失败|检查运行身份、服务权限、后端地址及绑定响应结构|
|MQTT 上报失败|核对绑定设备凭据、broker 地址和网络；仅支持 tcp，不支持 WebSocket/TLS|
|读取耗时超过周期|单点读取串行累积；减少点量并检查超时对象，不将配置周期视为硬实时保证|
|画面保留旧值|当前没有设备状态/点质量发布；需平台依据时间戳识别过期值|

不支持 BBMD 注册、路由 NPDU、Forwarded-NPDU、MS/TP 直连、COV、分段、复合属性、数组索引及批量读。尚无真实厂家设备兼容或认证声明。

## 开发检查

```sh
go test ./...
```

## 许可证与参考资料

本目录自研源码采用 [MIT](LICENSE)，保留其版权、许可和免责文字。没有引入 gobacnet 或旧 AGPL 协议 SDK，也没有重授权原商业代码。

平台 SDK 依赖是 `github.com/thingspanel/device-connector-sdk-go v1.1.0`，SDK 自身无额外模块依赖；控制 MQTT 新增 Eclipse Paho v1.5.0（EPL-2.0 / EDL-1.0 双许可，保留原授权），及 gorilla/websocket、golang.org/x/net、x/sync 的 BSD 类依赖，见 THIRD_PARTY.md。SDK v1.1.0 的官方 Apache-2.0 追溯授权与范围声明保存在 licenses/device-connector-sdk-go/。自研代码 MIT 不代表第三方组件自动获得 MIT 授权。

协议语义参考 [BACnet 资料入口](https://bacnet.org/)、[公开通信行为文档](https://bacpypes3.readthedocs.io/en/latest/gettingstarted/running.html) 和 [OASIS MQTT 3.1.1](https://docs.oasis-open.org/mqtt/mqtt/v3.1.1/os/mqtt-v3.1.1-os.html)，未复制第三方实现、文档或样例。完整 ASHRAE Annex J PDF 本轮未能访问，尚未作完整标准逐条验证。


## 授权写入与 MQTT 控制

写权限只从服务接入点 voucher 读取，设备 protocol_config 不能自行打开开关或扩大写规则。配置示例：

```json
{"scope":"building-control","targets":["192.0.2.20:47808"],"points":[{"name":"setpoint","object_type":2,"object_instance":0}],"write_enabled":true,"write_rules":{"setpoint":{"type":"real","min":10,"max":30,"priorities":[8]}}}
```

仅使用经设备资料确认可写且支持优先级的对象；上例是结构说明，不代表任何厂商型号。支持 real、signed、unsigned、enumerated 和 boolean。整数拒绝小数，布尔不接受数值替代，数值必须有限并处于配置范围。请求必须显式给出允许的优先级1–16；6为保留优先级，拒绝使用。不要将多个控制方配置为同一优先级。

为每台绑定设备使用其 MQTT username/password 建立长连接，精确订阅 `plugin/campus-bacnet/devices/command/<平台device_number>/+`，不使用跨设备 `+/+` 或额外服务 MQTT 账号。控制期间遥测复用该设备长连接。订阅确认及生产 broker ACL 仍须在实际平台核验；没有跨设备控制能力。绑定增删及凭据变化约2秒刷新，每条命令都重新查权，写前再次比对绑定。撤权后的消息被拒绝，订阅随后移除。

命令示例（topic 最后一段为全局唯一 message_id）：

```json
{"method":"write_property","params":{"point":"setpoint","value":24,"priority":8}}
```

释放指定优先级：

```json
{"method":"release_property","params":{"point":"setpoint","priority":8}}
```

释放发送 BACnet application NULL，不是数值0；实际有效值可能转为更高/更低优先级值或 Relinquish_Default。WriteProperty 收到 SimpleACK 后仍独立重新读取设备身份与点值；设值读回不同则回应失败，不把被更高优先级覆盖当作生效。释放成功只表示协议确认并完成有效值读回，不宣称检查了整个 Priority_Array。

回应 topic 为 `devices/command/response/<message_id>`，JSON 为 `{"result":0,"values":{"setpoint":24}}` 或 `{"result":1,"errcode":"not_confirmed","message":"..."}`；读回失败/超时不虚报成功，禁止自动重试未确认写入。成功命令的读回结果另发布到设备遥测 topic。HTTP 命令入口不代替 MQTT 控制。

必须设置 `CONTROL_DEDUP_FILE` 为受保护、持久化且可写的日志文件路径。消息ID在网络写入前落盘并 fsync，重复消息拒绝执行，包括进程重启后；失败消息也消耗ID。日志超过2MiB或写入失败即拒绝控制。仅支持单进程独占日志，不适用于多副本并发控制；不能删除日志后继续承诺去重。正式部署需要持久卷。根只读容器须显式挂载可写状态卷。尚未完成生产部署安全验收。

写入依据：[BACnet 官方编码说明](https://bacnet.org/wp-content/uploads/sites/4/2022/08/Encoding.pdf) 的 WriteProperty 上下文标签与 priority 编码；[命令优先级说明](https://ecostruxure-building-help.se.com/foresight/topics/show?id=4489&locale=en-US&prerelease=false&productversion=1.0) 对1–16优先级及全NULL时使用释放默认值的说明。仅参考公开语义，未复制第三方实现或样例代码。未声称实机控制验收或标准完整认证。

只读根文件系统安装必须把专属持久目录挂载到 /state（UID/GID 10001 可写），并设置 CONTROL_DEDUP_FILE=/state/command-dedup.log。/tmp 不能满足持久化要求；没有日志卷时控制保持拒绝，不能跳过幂等。当前未确认实际Agent的持久化挂载字段，不在 device-connector.yaml 虚构字段；需安装器维护方提供支持后才能在该安装链路启用控制。


## 受管部署的持久去重目录

镜像以10001:10001运行，默认CONTROL_DEDUP_FILE=/state/command-dedup.log。镜像内空目录不代表持久化；必须把独占持久目录绑定到/state，宿主目录属主10001:10001且模式0700。参考 `deploy/compose.managed-state.example.yaml`，由平台管理端注入运行身份、实例和MQTT地址。该示例不虚构DeviceConnectorManifest的卷字段；实际Agent须支持相同绑定挂载，否则只能保持写入关闭。

### 旧单例安装器限制

启用控制所需持久卷必须按真实安装UUID隔离。仅按插件ID建立旧单例的安装平台不支持此控制部署，不能去掉卷或隔离校验来开启写入；应由安装负责人对齐运行实例、运行用户和0700状态目录。

### 状态目录打包

构建阶段将0700的state目录置于被复制树内，再以10001:10001属主复制到镜像根，以保留/state的目录模式。复制空目录内容到新目标不能保证顶层模式继承。正式镜像应核对两架构/state为10001:10001和0700；持久卷挂载后的属主和权限仍需安装负责人独立核对。

## 平台回执兼容

成功回执严格仅包含 `result:0`；成功与失败 ACK 均不包含 `values`。设备读回业务值只通过独立遥测发布，避免与平台旧版字节封装字段冲突。
