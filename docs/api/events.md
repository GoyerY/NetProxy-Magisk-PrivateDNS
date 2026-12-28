# 实时事件

`GET /api/v1/events?topics=status,traffic`。主题用逗号分隔。省略 `topics` 默认订阅 `status`、`traffic`、`groups` 和 `subscriptions`，**不包含** `connections`。查看请求时请[显式订阅连接快照](/api/activity)。

使用一个共享连接；最多 8 个客户端，每个缓冲 8 帧，慢客户端可能断开。心跳每 10 秒一次，注释行不算事件。

事件超过 4 MiB 时，该主题改发 `api.event_too_large`。保持订阅，收到通知时用 GET 回读对应列表：`groups` 用 `/policy-groups`，`subscriptions` 用 `/catalog/groups`，`connections` 用 `/connections`。后续快照恢复正常大小后直接使用推送数据，无需轮询。

浏览器原生 EventSource 不支持 Authorization 请求头，使用 fetch。以下示例针对 NetProxy 每帧单行 JSON 的协议，保留跨块 UTF-8 与不完整帧。

```js
async function watch(address, secret, signal, receive) {
  const response = await fetch(address + '/api/v1/events?topics=status,traffic', {
    headers: secret ? { Authorization: 'Bearer ' + secret } : {},
    credentials: 'omit', redirect: 'error', signal
  })
  if (!response.ok) throw new Error(String(response.status))
  let pending = ''
  for await (const text of response.body.pipeThrough(new TextDecoderStream())) {
    pending += text
    const frames = pending.split('\n\n')
    pending = frames.pop()
    for (const frame of frames) {
      const [event, data] = frame.split('\n')
      if (event.startsWith('event: ') && data?.startsWith('data: ')) {
        receive(event.slice(7), JSON.parse(data.slice(6)))
      }
    }
  }
}
```

通过 AbortController 取消。临时故障可指数退避重连（例如 1 至 15 秒），401 / 403 不重试。无事件历史、无断点续传。断线即停止显示实时速率，重连后等待新的快照，不假设各主题到达顺序。

## 合并快照

每个事件的 data 行本身是完整响应对象。先检查 schema、ok 和 code。status 为服务状态；traffic.available 为 false 时清空速率，只有 started_at_millis 与 status.core_started_at_millis 相同且非零才能合并。groups 为完整策略组快照，运行时变化可在 40 毫秒窗口内合并。subscriptions 包含全部 Catalog 分组摘要，不含编辑凭据。

仪表盘直接读取服务端指标，无需使用客户端时钟计算：

- `uptime_seconds`：服务就绪后的运行秒数。首次读取用 `/service` 或 `status`，之后随 `traffic.status` 每秒更新。
- `traffic.status.uplink` 和 `downlink`：内核每秒采样的上传、下载速率（B/s）。`uplink_total` 和 `downlink_total` 是累计字节数。
- `traffic.status.sampled_at_millis`：服务端采样时间（Unix 毫秒）。首帧建立基线或流量不可用时为 0，不画点。相同实例的同一采样只画一次，新采样即使速率为 0 也要保留。

订阅列表和详情使用分组的 `expired` 判断是否过期。服务端按 `usage.expire`（Unix 秒）判断，订阅到期时通过 `subscriptions` 推送新摘要，无需轮询。

手动和自动测速共用 `groups`。按最新快照中的 `url_test_delay`（毫秒）展示延迟，缺失或为 0 表示没有有效值。一次测速可能收到多条相同的快照，也可能同时收到选择变化。事件不含测速任务标识或整组完成标志。

`GET /api/v1/service`、SSE `status` 和 `traffic.status` 都直接返回 sing-box 的资源占用率，缺少有效采样时为 `null`：

- `cpu_percent`：单个逻辑核心满载为 100%，多核并行可超过 100%。由服务端计算，客户端无需再对累计计数取差值。
- `memory_percent`：sing-box 已用内存占设备总内存的百分比，与 `/info` 中 netproxyd 自身的内存诊断指标无关。

<!-- api:events -->
