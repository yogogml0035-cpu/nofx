# 三服务部署与跨环境锁域

主栈和送测栈各自运行前端、Go 后端与独立 Harness 三个服务，一个镜像同时携带
两个服务二进制。两套后端共享同一个受控执行锁卷，保证同一真实账户最多只有一个
环境拥有写入资格；账户换环境必须显式交接。

## 宿主二进制

部署工具在宿主上用 `./scripts/deploy/build.sh` 构建一次，产物是
`./scratch/deploy`。下文命令都使用这个二进制，因为它需要 Docker CLI。
`./scripts/go run ./scripts/deploy` 在 Go 容器里运行，访问不到 Docker。

## 制品

`docker/Dockerfile.backend` 在同一构建阶段产出 `/app/nofx` 与 `/app/harness`，
运行时是同一个镜像，Harness 服务用 `entrypoint: ["/app/harness"]` 启动。镜像
标签就是制品契约：

| 标签 | 含义 |
| --- | --- |
| `io.nofx.image.binaries` | `nofx,harness` |
| `io.nofx.harness.protocol` | 内部协议版本（`harness.ProtocolVersion`） |
| `io.nofx.storage.schema` | 后端期待的存储 schema |
| `org.opencontainers.image.revision` | 构建提交 |

`./scratch/deploy image check --image <ref>` 会拒绝旧的双服务
镜像：标签必须同时命名两个二进制，且镜像内两个文件都可执行。

## Compose 与模板

`docker-compose.yml`、`docker-compose.prod.yml`、`docker-compose.stable.yml` 与
`docker-compose.isolated.yml` 都包含独立 Harness 服务。它没有宿主端口，只挂
自己的数据卷和证书目录，绝不挂后端 `.env`、业务数据卷或交易锁卷。

仓外的 `.nofx-local/compose.yml` 与
`.nofx-local/dev-offline/compose.override.yml` 由 `docker/deploy/*.yml` 渲染到
临时目录并校验，主协调者再复制到位：

```sh
./scratch/deploy compose render \
  --out /tmp/nofx-render --sha <候选SHA> \
  --cert-dir <主栈证书> --dev-cert-dir <送测证书> \
  --env-file <主栈env> --dev-env-file <送测env> \
  --main-data-dir <主栈数据目录>
```

渲染会拒绝重复的部署 ID，且绝不写入 `.nofx-local/`。`infra-check` 用占位路径
渲染同一份模板并对两个文件跑 `docker compose config`。

## 环境变量

| 变量 | 消费方 | 示例 |
| --- | --- | --- |
| `NOFX_DEPLOYMENT_ID` | 后端、锁卷记录 | `nofx-main` / `nofx-dev-offline` |
| `NOFX_EXECUTION_VOLUME` | 后端锁目录 | `/execution` |
| `NOFX_HARNESS_IMAGE` | Compose Harness 服务 | `nofx-local/backend:<sha>` |
| `NOFX_SERVICE_CERT_DIR` | Compose 证书父目录（含 `backend/` 与 `harness/` 子目录） | `./certs` |
| `NOFX_HARNESS_URL` | 后端任务提交客户端 | `https://nofx-harness:8787`（`docker-compose*.yml`、`dev-offline`）/ `https://harness:8787`（`main-compose.yml`） |
| `NOFX_HARNESS_SERVER_NAME` | 后端 mTLS 服务端证书校验名 | `nofx-harness`（`docker-compose*.yml`、`dev-offline`）/ `harness`（`main-compose.yml`） |

服务发现走 Compose 内网名：Harness 通过 `nofx` 访问后端，Harness 服务本身在主栈
里叫 `harness`、在送测栈里叫 `nofx-harness`。私钥与实际值不入库、不入镜像、
不入日志。

## 证书

每套栈有独立 CA 与服务证书。`NOFX_SERVICE_CERT_DIR` 为父目录，下面按服务拆分为
`backend/{ca.crt,backend.crt,backend.key}` 与
`harness/{ca.crt,harness.crt,harness.key}`，`ca.key` 必须放在两个运行挂载目录之外。
Harness 监听要求客户端证书，后端证书带 `extendedKeyUsage=serverAuth,clientAuth`
用于调用 Harness，Harness 容器健康检查使用自身的 `harness.crt`/`harness.key`。
存量宿主若仍使用扁平证书目录，须迁移到 `backend/` 与 `harness/` 分目录并重新渲染仓外
`.nofx-local/compose.yml` 与 `.nofx-local/dev-offline/compose.override.yml`。
`NOFX_HARNESS_TLS_LISTEN_ADDR` 严格可选：未设置时没有监听、协程和日志。

## 锁卷布局

两套栈共享一个受控卷：

```text
<volume>/
  .nofx-execution-volume          {"schema":1,"volume_id":"nofx-execution",...}
  deployments/nofx-main.json      部署登记
  deployments/nofx-dev-offline.json
  owners/<账户摘要>.json           环境归属记录（原子替换）
  <账户摘要>.lock                 内核 flock 文件，从不替换
```

`accountlock.Open` 在任何授权前拒绝缺失、不可读或外来的卷标识。账户摘要是
`sha256(venue, environment, account_id)`，卷上没有明文账户 ID、UID 或凭证。锁
文件按摘要命名且从不替换；归属记录用临时文件加 rename 原子写入。

`./scratch/deploy volume init|check` 负责预置与校验卷标识和
部署登记。

## 跨环境互斥

取得账户按顺序经过三步：

1. `<账户摘要>.lock` 上的内核 flock，证明其他进程都已退出；
2. 归属记录，证明账户属于本部署或已被显式释放；
3. 账户状态核对与授权代次，二者都在持有者可写之前落库。

第一个环境持锁时，第二个环境收到 `ACCOUNT_BUSY`。第一个进程死亡后内核会
释放 flock，但归属记录仍指向第一个部署，第二个环境收到
`ACCOUNT_HANDOFF_REQUIRED`。容器退出永远不会抢占账户。独立子账户摘要不同，
可以并行运行。

## 显式交接

账户换环境是操作员流程：

1. 在原环境停止自主写入者，等待停止确认。
2. 核对原环境：该账户没有 `desired_state=running` 的交易员、没有
   `granted` 的 `account_execution` 行、没有未决手动动作。把计数和核对来源
   写进 JSON 证据文件。
3. 释放归属：

   ```sh
   ./scratch/deploy handoff \
     --dir <锁卷> --account-key <摘要> \
     --from nofx-main --to nofx-dev-offline \
     --handoff-id <唯一ID> --evidence evidence.json
   ```

4. 在接收环境启动交易员，下一次授权会把归属记录改写成自己。

交接要求证据里 `live_writers=0` 且 `pending_actions=0`，并拒绝不属于
`--from` 部署的账户。没有强制开关：原环境已消失时，必须先从它的数据库或
备份完成核对。

## 新实盘账户

新实盘账户默认归属主栈。送测栈使用模拟端点（`GATE_API_BASE_PATH` 指向假
上游）或明确分配的独立账户。送测部署 ID `nofx-dev-offline` 与主栈
`nofx-main` 不同，归属记录才能区分两个环境。

## 单服务更新

Harness 的服务名以渲染后的 Compose 文件为准，各栈的 `SERVICE=` 不同：

```sh
make update-service SERVICE=harness NOFX_UPDATE_STACK=iso \
  NOFX_ISO_TICKET=<票号> NOFX_ISO_PORT_BASE=<端口基数>
make update-service SERVICE=harness NOFX_UPDATE_STACK=main NOFX_UPDATE_NO_BUILD=1
make update-service SERVICE=nofx-harness NOFX_UPDATE_STACK=dev-offline
```

该目标只构建、改标签并重建指定服务，等待健康后逐项比较前后容器 ID。iso 槽位
和主栈（`.nofx-local/compose.yml`）里服务名是 `harness`；送测栈
（`docker-compose.yml` 加 override）里叫 `nofx-harness`。重建后的服务必须保留原
宿主端口和兼容性标签。端口变化会失败，只有确实要换端口时才传
`NOFX_UPDATE_EXPECT_PORT_CHANGE=1`；协议或存储标签变化会明确要求协调更新，
`NOFX_UPDATE_COORDINATED=1` 本身不允许换端口。重建出的后端或 Harness 镜像若
`org.opencontainers.image.revision` 缺失或为 `unknown` 会被拒绝：Makefile 会把
工作树 HEAD 传入 iso 与送测栈的构建，标签才带真实提交。整栈路径（`make up`、
`make main-stack`）仍可用。

## 部署检查

`GET /api/workspace/recovery`（31 票）返回部署检查消费的汇总：

```json
{
  "status": "ready",
  "phase": "running",
  "expected": 3,
  "recovered": 3,
  "stopped_by_user": 0,
  "wrongly_restarted": 0,
  "conflicts": [],
  "pending": [],
  "restricted": [],
  "reasons": []
}
```

`./scratch/deploy recovery check --url <url> [--token <t>]` 只有在
`status=ready`（CLI 仍兼容旧值 `ok`）、没有误启用户已停止的交易员、冲突/未决/受限都为空，且
`recovered >= expected` 时才通过。空汇总（`expected=0`）按失败处理：该端点
是面向用户的恢复视图，不是「无需恢复」的权威声明。缺端点、非 200、JSON 无效、
受限或失败状态、任何冲突或未决对象都会非零退出并打印汇总，绝不只看 HTTP 200。

## 已删除的停机门槛

「交易员必须全部停机」和「不得出现自动恢复日志」两道部署门槛已删除。重建
不再要求停交易员或清空仓位。保留的是构建来源（干净 `git archive`、SHA
标签）、数据隔离、启动迁移与健康检查。`infra-check` 会在旧门槛字符串回到
部署脚本、Makefile 或测试时失败。
