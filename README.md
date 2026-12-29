# ThingsPanel 园区 BACnet/IP 只读连接器

通过 BACnet/IP 发现楼控设备，按已确认的对象点表采集当前值，并使用 ThingsPanel 绑定设备的凭据发布遥测。连接器仅提供只读接入，不执行设备控制。

## 支持范围

|功能|状态与边界|
|---|---|
|明确目标单播发现|支持 IPv4 地址或可解析为 IPv4 的主机名及 UDP 端口|
|局域网 Who-Is/I-Am|已实现显式子网广播目标；真实局域网设备兼容性待验证，不默认扫描全网|
|设备识别|核对 Device.Object_Identifier，重复实例来自不同地址时拒绝发现结果|
|点表采集|未分段 ReadProperty，读取 Present_Value；支持已实现的数值、枚举、布尔、对象标识等标量|
|平台绑定|SDK 查询服务接入绑定，通知触发刷新，发布前重新核对绑定、配置及凭据|
|遥测上报|MQTT 3.1.1 短连接，QoS1 等待 PUBACK，JSON 发布至 devices/telemetry|
|写入与控制|不支持，命令明确返回只读提示|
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

清单中的镜像名为本地候选名称，不代表已有公开镜像或签名安装目录。容器使用非 root 用户和静态程序，不要求配置或日志写盘。运行容器时必须按实际网络选择能到达设备的方式；容器局域网广播尚未验证。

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

不支持 BBMD 注册、路由 NPDU、Forwarded-NPDU、MS/TP 直连、COV、分段、复合属性、数组索引、批量读及写入。尚无真实厂家设备兼容或认证声明。

## 测试与模拟器

```sh
GOMAXPROCS=2 go test -race ./...
GOMAXPROCS=2 go vet ./...
```


## 许可证与参考资料

本目录自研源码采用 [MIT](LICENSE)，保留其版权、许可和免责文字。没有引入 gobacnet 或旧 AGPL 协议 SDK，也没有重授权原商业代码。

唯一直接依赖是 `github.com/thingspanel/device-connector-sdk-go v1.1.0`，自身无额外模块依赖。SDK 采用 Apache-2.0，官方追溯授权覆盖 v1.1.0；许可和范围声明见 `licenses/device-connector-sdk-go/`。自研代码 MIT 不代表第三方组件自动获得 MIT 授权。

协议语义参考 [BACnet 资料入口](https://bacnet.org/)、[公开通信行为文档](https://bacpypes3.readthedocs.io/en/latest/gettingstarted/running.html) 和 [OASIS MQTT 3.1.1](https://docs.oasis-open.org/mqtt/mqtt/v3.1.1/os/mqtt-v3.1.1-os.html)，未复制第三方实现、文档或样例。完整 ASHRAE Annex J PDF 本轮未能访问，尚未作完整标准逐条验证。
