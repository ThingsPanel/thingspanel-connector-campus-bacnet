# 第三方依赖

- github.com/thingspanel/device-connector-sdk-go v1.1.0：保持原授权；发行包缺LICENSE，完整交付许可仍待维护方补证。
- github.com/eclipse/paho.mqtt.golang v1.5.0：LICENSE 声明 EPL-2.0 / EDL-1.0 双许可，保留 LICENSE/NOTICE；不更改其授权。用于 MQTT 长连接、精确订阅及回应，不复制其实现为 MIT。
- github.com/gorilla/websocket v1.5.3、golang.org/x/net v0.27.0、golang.org/x/sync v0.7.0：BSD类许可，保留原版权与免责条件。

本目录自研代码 MIT 不涵盖上述第三方授权；依赖由 go.mod/go.sum 锁定。对应原始声明归档于 licenses/，SDK官方追溯许可原文已附，不以自有MIT重授权SDK；基础镜像组件保留各自声明。
