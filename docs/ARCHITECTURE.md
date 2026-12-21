# maa-EZGUI 系统架构、核心算法与工程实现设计

- **文档版本**：v1.0（设计定稿）
- **关联文档**：[需求规格说明书（SRS）](SRS.md) · [项目主页](../README.md)

---

## 1. 总体架构设计

### 1.1 模块化单体与清晰扩展边界

`maa-EZGUI` 采用 **Go 单二进制模块化单体 + 内嵌 Vue 3 SPA + 单文件 SQLite** 架构，通过显式接口边界将控制面核心逻辑与底层平台细节解耦：

```text
                ┌──────────────────────────────────────┐
                │   Vue 3 + TS + Vite (PWA / embed)    │
                │  Zashboard 风格 + 桌面 MAA 快捷清单   │
                └───────────┬──────────────┬───────────┘
                     HTTP + SSE (API)     WS (鉴权反代)
                            ▼              ▼
┌───────────────────────────────────────────────────────────────────┐
│                maa-EZGUI Go Control Plane (单二进制)               │
│  [api]        鉴权会话 / 频控 / OpenAPI REST / SSE / ws-scrcpy 反代│
│  [task]       Declarative Schema 校验 / OOP 任务模型 / TOML 编译器 │
│  [schedule]   日/周/额外排程展开 / 去重键 / 补偿窗口队列            │
│  [coordinator]单设备 Actor 协调器 / 隐藏锁 / 5m 宽限关机 / 恢复仲裁 │
│  [update]     MAA 冻结包事务 & 回滚 / B 服 APK 流式安装即删事务     │
│  [incident]   三层黑匣子证据抢救 / 日志与截图留存策略               │
│  [store]      SQLite (modernc.org/sqlite, WAL, 事务边界)           │
└───────┬───────────────────┬──────────────────┬────────────────────┘
        │                   │                  │
        ▼                   ▼                  ▼
 [DeviceAdapter]        [Executor]      [ScreenAdapter / Catalog]
  · v1.0: Redroid+ADB    · v1.0: maa-cli · v1.0: ws-scrcpy (127.0.0.1)
  · 未来: Android 真机    · 未来: MaaCore · 未来: PRTS Wiki Catalog
  · 未来: Windows Agent    直连回调执行器
```

**多端演进原则**：
- 领域模型显式区分 `Node（控制主机） / Target（被控设备） / Runtime（执行器）`；
- 前端只消费后端返回的 `Capabilities`（如 `canPowerControl`、`canStreamScreen`、`canInstallApk`）和可执行动作，绝不硬编码平台判断；
- v1.0 全部使用本地编译时注册的 Adapter，未来接入 Windows 远控端（Go 单文件 `.exe`）或 Android 真机（授权 ADB）时，仅需通过版本化 RPC 协议实现对应 Adapter。

---

## 2. 四大核心算法与机制

### 2.1 算法 A1：设备协调器与 5 分钟宽限状态机（隐藏底层锁）

所有对设备的启动、停止、MAA 执行、更新预留和屏幕会话变更，均由单个 Go `Coordinator` Actor 串行仲裁，彻底替代旧脚本的分散 `flock` 与直接关机命令。

#### 正交状态模型（避免状态组合爆炸）

| 维度 | 取值 |
| :--- | :--- |
| **设备电源态（`device_state`）** | `OFF` / `BOOTING` / `READY` / `STOPPING` / `FAULT` |
| **独占操作态（`operation`）** | `NONE` / `PRELAUNCH` / `RUNNING` / `CANCELLING` / `UPDATING` / `RECOVERING` |
| **屏幕租约集合（`leases`）** | `0..N` 个活跃浏览器标签页会话（每 10s 心跳，35s 无心跳自动过期） |
| **关机宽限截止（`grace_until`）** | 可选单调时钟 + 持久化 UTC 时间戳（默认 `now + 300s`） |
| **代际防竞态栅栏（Fencing）** | 单调递增 `state_version` + 唯一 `operation_id` |

#### 核心裁决规则

1. **安全关机谓词**（仅当全部为真才允许停机）：
   ```text
   can_shutdown =
       target.supports_power_control
       AND device_state == READY
       AND operation == NONE
       AND active_leases == 0
       AND keep_alive == false
       AND runnable_queue_count == 0
       AND now >= grace_until
   ```
2. **代际栅栏防误关机算法**：
   ```text
   onLastLeaseReleased():
       state_version += 1
       grace_until = now + 300s
       persist(device_state)
       scheduleTimer(ShutdownCheck{expected_version: state_version, deadline: grace_until})
       immediatelyConsiderQueuedRuns()   # 注意：宽限期只延迟关机，不延迟等待中的定时任务

   onShutdownCheck(expected_version, deadline):
       if expected_version != state_version: return   # 旧定时器作废（例如第 299 秒重连）
       if deadline != grace_until: return
       if NOT can_shutdown(): return
       device_state = STOPPING
       executeBoundedDockerStop() -> device_state = OFF
   ```
3. **关键用户交互映射**：
   - **打开游戏**：创建屏幕 Lease → 若 `OFF` 则执行 `docker start` → `adb connect 127.0.0.1:5555` → 等 `sys.boot_completed == 1` 与包管理器就绪 → 若游戏未运行则启动 B 服客户端 → 返回投屏地址；
   - **打开屏幕**：创建屏幕 Lease → 仅附着现有画面，不重启游戏；
   - **退出屏幕**：立刻释放当前标签页 Lease；若为最后一个 Lease，启动 300s 宽限倒计时并立刻检查是否有因手操而延后的定时任务；
   - **MAA 运行期开屏**：保持 `operation == RUNNING`，允许协同手操，顶部实时显示当前步骤；点「终止任务并接管」进入 `CANCELLING` → 安全终止 `maa-cli` → 保留当前屏幕 Lease → 转为 `READY / NONE`。
4. **崩溃恢复安全边界**：
   - 容器拉起/游戏预启动阶段失败（尚未进入实质局内操作）：保留原 CT-B 自动重试策略（最多 3 次，2/4/8s 退避）；
   - 进入实质任务步骤后崩溃或异常中断：抢救三层黑匣子证据后标记为 `interrupted/unknown`，**不盲目重跑可能消耗理智/源石的步骤**；手操 Lease 存在时绝不强制重启容器；任何情况下绝不清游戏数据。

---

### 2.2 算法 A2：OOP 组合式任务展开、去重与有界补跑

#### 组合层次约束（结构上消灭循环引用）

```text
StepDefinition (嵌入的声明式 JSON Schema)
  ↓ 实例化
StepInstance (独立 id + definition_id + enabled + params)
  ↓ 有序组合
SingleTask (mode: visual | source, steps[], post_action)
  ↓ 引用（仅可引用 SingleTask）
DailyPlan (entries: {at, sequence, task_ref}[])
  ↓ 引用（可引用 DailyPlan 或 SingleTask 或混编）
WeeklyPlan (entries: {weekday, kind: daily|task, daily_id?, task_ref?, at?}[])

ExtraTask (独立一次性/临时/未来事件入口 -> 直接生成 Run)
```

- **引用规则**：
  - `WeeklyPlan` 引用 `DailyPlan` 时，**直接继承**该 `DailyPlan` 内部的时间槽，不再覆写时间；且被周计划引用的日计划不会自动独立生效（仅显式启用的根 Schedule 产生触发）。
  - `WeeklyPlan` 直接引用 `SingleTask` 时，在条目中指定 `weekday` 与 `local_time`。
  - 首页「一键长草」点 `Link Start!` 生成 `origin = 'overview_ephemeral'` 的临时 `Run`，不改写任何模板。

#### 排程展开与防重入算法

`maa-ezgui.service` 负责自启和故障恢复。`serve` 启动后立即检查，此后对齐每个整分钟，展开后通知协调器处理队列。手动 `enqueue` 复用同一引擎，经本地 Unix Socket 唤醒协调器。

生效序列按其时区展开从 SQLite 上次游标之后到当前时刻的时段，包括停机期间错过的时段。入队和游标推进在同一事务内完成，按任务块路径和计划时间去重。应用空序列也不会恢复旧计划。只有从未应用序列的安装才按以下旧计划补偿窗口处理。

```text
BEGIN IMMEDIATE:
  for each enabled schedule:
      window_start = max(schedule.last_expanded_at, now - schedule.catchup_sec)
      for each slot in expand(schedule, tz=schedule.timezone, (window_start, now]):
          entry_path   = stable_id_path(slot)     # 使用稳定 ID，而非数组下标
          scheduled_at = toUTC(slot.local_time)
          expires_at   = scheduled_at + schedule.catchup_sec
          snapshot     = freezeTaskChain(slot.task_ref)
          INSERT OR IGNORE INTO run (
              origin='schedule', schedule_id, entry_path,
              scheduled_at, expires_at, snapshot_json, snapshot_hash, status='queued'
          )  -- 受 UNIQUE(schedule_id, entry_path, scheduled_at) 严格去重
      schedule.last_expanded_at = now
COMMIT
```

- **结构变更防回溯**：新建或修改排程结构时，将 `last_expanded_at` 推进至当前生效时间，不为过去时段补建历史任务。
- **手操让路与补跑调度**：
  - 定时任务到点时若存在活跃屏幕 Lease，任务停留在 `queued`（**绝不记为失败尝试**），待最后一位用户退出屏幕后立刻被 `Coordinator` 拉起（只要未超过 `expires_at`）；
  - 队列优先级：用户显式触发的单次任务 > 到期更早的定时任务；
  - 可安全重试的预启动错误按 `30s → 120s → 300s` 退避，且仅在下一次开始时间 `< expires_at` 时重试。

---

### 2.3 算法 A3：单次任务编译 TOML、实时步骤解析与三层黑匣子

#### 单次任务编译流水线

```text
Frozen SingleTask Snapshot
  → 按 schema_version 校验全部启用步骤参数
  → 剥离设备层前置动作（如 Android 容器唤醒由 Coordinator 执行，不写入 TOML）
  → 预设展开（如「剩余理智」编译为无吃药/无碎石/不限次数的标准 Fight）
  → 依次输出 [[tasks]]，生成编译对照表 sidecar:
      ordinal (1..N) → step_instance_id → task_type → display_name
  → 写入当前 Attempt 私有临时文件 attempts/<attempt-id>/input.toml
  → 解析一次 current 软链获得固定 bundle_id，构造纯净环境变量执行 maa-cli
```

- **源码模式任务（Raw TOML）**：入队时冻结原文件文本快照与 SHA-256 哈希，直接原样执行，绝不从可视化结构反向覆盖。

#### 实时步骤进度解析（基于 `maa-cli v0.7.8` 源码核验）

经审计 `maa-cli v0.7.8` 源码，`maa-cli` 回调在 `Info` 级别会向 **`stderr`** 输出任务链状态（如 `Recruit Start`、`Recruit Completed`、`Infrast Start`、`Fight Error`），而默认日志级别为 `Warn`。因此每次执行必须注入：

```text
MAA_LOG=info
MAA_LOG_PREFIX=Never
MAA_DATA_DIR=<bundle>/data
MAA_CONFIG_DIR=<managed-config>
MAA_CACHE_DIR=<attempt>/cache
MAA_STATE_DIR=<attempt>/state
TZ=Asia/Shanghai
```

解析与进度推送算法：
1. 并发消费 `stdout` 与 `stderr`，去除 ANSI 控制符并同步落盘原始日志；
2. 维护有序游标 `cursor` 对照编译 `sidecar`：收到 `<TYPE> Start` 时匹配下一个预期序号的同类型步骤（因此同一任务中的**两个 `Fight` 步骤按序号精确区分**，不会互相覆盖）；
3. 更新 SQLite `step_result` 并通过 SSE 广播给总览与屏幕状态条：`正在运行：基建换班 (3/8)`；
4. **诚实降级**：若出现乱序、源码模式无精确清单或日志丢失导致置信度下降，切换显示 `任务运行中 · 详细进度同步中`，绝不伪造百分比；
5. 任务结束时综合校验「进程退出码 + Task Summary + 终态事件」判定最终结果。

#### 三层黑匣子抢救机制

失败、超时或被异常中断时，**在重启或停机容器前**按独立短超时（如各 5s）并行采集并写入 `attempts/<attempt-id>/evidence/`：
1. **MAA 层**：完整 `stdout.log` / `stderr.log`、`MAA_STATE_DIR` 内 MaaCore 日志、输入配置哈希与任务总结；
2. **Android 层**：有界 `adb logcat -d -t 500`、Redroid 容器最近日志与退出状态；
3. **视觉层**：立即 `adb exec-out screencap -p` 保存失败截图（采集失败不阻塞事故入库）。

同时若期间发生人工介入，写入 `intervention` 记录（发生时间、当前步骤序号、动作类型），为后续“按功能步骤断点复位”提供完整上下文。

---

### 2.4 算法 A4：设置内双轨更新中心（MAA 冻结回滚 + APK 安装即删）

#### 关键源码发现与 MAA 冻结运行机制

源码审计确认：`maa-cli v0.7.8` 的 `maa run`（甚至 `--dry-run`）会无条件调用 `installer::hot_update::update()`，仅设 `[resource].auto_update = false` **不足以**完全禁止在线更新。

因此采用 **“运行态冻结 + 更新态隔离”** 双模式设计：
- **v1.0 默认零 Fork 冻结方案（Loopback Frozen Mirror）**：
  - 设置 `[resource].auto_update = false`；
  - 将受管 `cli.toml` 的 `[hot_update].api_url` 指向 Go 进程内建的 `127.0.0.1` 私有只读回环端点，该端点**仅返回当前已锁定 `bundle_id` 中的冻结资源文件与 ETag，严禁回源外网**；
  - 每次 `Attempt` 从冻结 Bundle 复制初始化私有 `MAA_CACHE_DIR`。
  - *（后续演进选项：可向上游提 PR 或维护极简补丁增加 `MAA_EZGUI_FROZEN=1` 与结构化 NDJSON 事件输出，与当前架构完全兼容。）*

#### MAA 版本化 Bundle 与一键回滚事务

目录结构：
```text
/var/lib/maa-ezgui/maa/
  releases/<bundle-id>/       # bin/maa + data/{lib,resource,MaaResource} + cache/ + manifest.json
  current -> releases/<bundle-id>
  staging/<candidate-id>/
```

更新状态机：`DISCOVERED → OBSERVING (1h) → DOWNLOADING → VERIFYING → READY → ACTIVATING → ACTIVE | FAILED`

1. 发现新稳定版后记录 `first_seen_at`，`eligible_at = first_seen_at + 3600s`（手动点「立即更新」跳过 1h 观察期，但不跳过校验与空闲保护）；
2. 在隔离的 `staging/` 目录下载并组装完整候选 Bundle（含 CLI、Core、基础资源与热更新资源）；
3. 使用候选 Bundle 的冻结环境，对所有启用的可视化任务与源码任务逐一执行 `--dry-run` 预检；
4. 待 `Coordinator` 空闲并获取 `UPDATING` 独占态后，写入激活意图 → 同文件系统创建 `current.new` 并原子 `rename` 覆盖 `current` + `fsync` 父目录 → 校验生效后提交；
5. **留存与回滚**：仅保留「当前版本 + 1 个已验证旧版本」；点击「手动回滚」执行同款原子切换并将被回滚候选版加入临时自动跳过清单（防止 1 小时后又自动升回去）。

#### B 服 APK 流式校验、覆盖安装与即删事务

状态机：`DISCOVER → OBSERVE (1h) → STREAM → VERIFY → WAIT_IDLE → PREPARE_DEVICE → INSTALL → VERIFY_INSTALLED → CLEANUP`

1. 自动更新仅适用于已确认安装的设备，发现新版本后观察 1 小时。ADB 不可用时保留上次版本供展示，暂停自动下载。确认未安装时由用户手动发起首次安装。
2. 检查 `/var/lib/maa-ezgui/apk-staging/` 所在分区剩余空间（至少满足 `max_apk_bytes + 安全余量`）；
3. 通过白名单域名流式 HTTPS 下载至私有 `.part` 文件，核对文件大小和摘要。内置 B 服官方源使用哔哩哔哩提供的 MD5 检查传输完整性，MD5 无法证明签名者身份。
4. 严格静态验真（Android 工具链）：
   - Android 原生工具 `apksigner verify --verbose --print-certs` 验证 APK 签名并要求单一签名者。官方源可选固定签名证书 SHA-256 指纹，自定义清单必须固定指纹。配置后均严格比对。
   - 核验包名、`arm64-v8a` ABI 存在、`versionCode` 严格大于已安装版本；
5. 切入 `UPDATING` 独占态 → 确保 Redroid 与 ADB 就绪 → 检查容器 `/data` 剩余空间 → 执行 `adb -s 127.0.0.1:5555 install -r <verified.apk>`。覆盖升级时 Android 还会检查新旧签名兼容性。若自动更新在取得设备租约后发现游戏已卸载，候选包退回观察状态，等待手动安装。全程不卸载应用或清除数据。
6. 核验设备已安装 `versionCode` 升级成功；
7. **无条件立即清理（不留旧包）**：无论安装成功、失败还是取消，立即删除 `apk-staging/` 中临时 APK 文件，SQLite 仅记录版本/哈希/结果审计日志；服务启动时自带清理器回收异常断电遗留的 `.part` 文件。

---

## 3. 代码结构与数据库设计

### 3.1 Go 与前端目录布局

```text
maa-ezgui/
├── cmd/maa-ezgui/          # 单二进制入口：serve / enqueue / drain / reconcile
├── internal/
│   ├── app/                # 依赖装配、配置加载、优雅退出
│   ├── api/                # HTTP Router、Auth/RateLimit、SSE Hub、ws-scrcpy 反代
│   ├── store/              # SQLite 连接池、Migrations、在线热备与事务封装
│   ├── task/               # Schema 校验、OOP 任务模型、TOML 编译器、快照冻结
│   ├── schedule/           # 排程展开、去重、有界补偿
│   ├── coordinator/        # 单设备 Actor、租约、5m 宽限关机、恢复裁决
│   ├── device/             # 受限宿主机适配器（Redroid Docker / ADB / 能力声明）
│   ├── maa/                # 冻结镜像端点、maa-cli 执行器、实时步骤解析器
│   ├── update/             # MAA Bundle 事务回滚、B 服 APK 校验安装即删流水线
│   └── incident/           # 三层黑匣子采集与留存清理
├── contracts/              # 前后端解耦契约：openapi.yaml / events/ / schemas/
├── schemas/tasks/          # 声明式任务功能 Schema（AI 分级闸门维护目录）
├── web/                    # Vue 3 + TS + Vite + Tailwind（core/ api/ features/ ui/ pages/）
│   └── embed.go            # 将 web/dist 编译内嵌进 Go 单二进制
├── deploy/                 # systemd 面板服务、受限提权 helper、CT-B 部署脚本
└── docs/                   # SRS.md / ARCHITECTURE.md
```

**前端可迁移架构约定**：
- `contracts/openapi.yaml` + `contracts/schemas/` 为唯一前后端协议；API 不返回 Vue 组件名或样式类；
- `web/src/core/` 为纯 TypeScript 领域逻辑，不依赖 Vue/Pinia/具体组件库；
- `web/src/ui/` 封装 Design Tokens（深浅主题/间距/圆角/密度）与声明式 Schema 表单渲染器，未来换肤或更换框架零伤后端与领域层。

### 3.2 SQLite 核心数据表（WAL + 外键强约束）

所有时间戳使用 UTC 毫秒整数；数据库仅存结构化状态与证据相对路径，不存大体积日志/图片 Blob；绝不在持有数据库事务期间等待 ADB、下载文件或执行 MAA。

```sql
-- 1. 单次任务与日/周计划
CREATE TABLE single_task (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  mode TEXT NOT NULL CHECK (mode IN ('visual', 'source')),
  revision INTEGER NOT NULL DEFAULT 1,
  visual_json TEXT,
  source_path TEXT,
  archived INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  CHECK ((mode = 'visual' AND visual_json IS NOT NULL AND source_path IS NULL)
      OR (mode = 'source' AND source_path IS NOT NULL AND visual_json IS NULL))
);

CREATE TABLE plan (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('daily', 'weekly')),
  name TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL
);

CREATE TABLE plan_entry (
  id TEXT PRIMARY KEY,
  plan_id TEXT NOT NULL REFERENCES plan(id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  task_id TEXT REFERENCES single_task(id),
  daily_plan_id TEXT REFERENCES plan(id),
  weekday INTEGER CHECK (weekday BETWEEN 0 AND 6),
  local_time TEXT, -- HH:MM
  CHECK ((task_id IS NOT NULL AND daily_plan_id IS NULL)
      OR (task_id IS NULL AND daily_plan_id IS NOT NULL))
);

CREATE TABLE schedule (
  id TEXT PRIMARY KEY,
  plan_id TEXT NOT NULL REFERENCES plan(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL DEFAULT 1,
  timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
  catchup_sec INTEGER NOT NULL DEFAULT 7200,
  last_expanded_at INTEGER NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1
);

-- 2. 执行队列、尝试、步骤结果与人工介入记录
CREATE TABLE run (
  id TEXT PRIMARY KEY,
  origin TEXT NOT NULL CHECK (origin IN ('schedule', 'manual', 'overview_ephemeral', 'extra')),
  schedule_id TEXT REFERENCES schedule(id),
  entry_path TEXT,
  scheduled_at INTEGER,
  expires_at INTEGER,
  request_key TEXT,
  snapshot_json TEXT NOT NULL,
  snapshot_hash TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled', 'expired')),
  available_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  finished_at INTEGER
);

CREATE TABLE attempt (
  id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL REFERENCES run(id) ON DELETE CASCADE,
  attempt_no INTEGER NOT NULL,
  bundle_id TEXT NOT NULL,
  operation_id TEXT NOT NULL,
  phase TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('preparing', 'running', 'cancelling', 'succeeded', 'failed', 'interrupted', 'cancelled')),
  started_at INTEGER NOT NULL,
  finished_at INTEGER,
  exit_code INTEGER,
  failure_class TEXT,
  evidence_path TEXT
);

CREATE TABLE step_result (
  attempt_id TEXT NOT NULL REFERENCES attempt(id) ON DELETE CASCADE,
  ordinal INTEGER NOT NULL,
  step_instance_id TEXT NOT NULL,
  task_type TEXT NOT NULL,
  display_name TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'stopped', 'unknown')),
  confidence TEXT NOT NULL CHECK (confidence IN ('high', 'degraded')),
  started_at INTEGER,
  finished_at INTEGER,
  result_json TEXT,
  PRIMARY KEY (attempt_id, ordinal)
);

CREATE TABLE intervention (
  id TEXT PRIMARY KEY,
  attempt_id TEXT REFERENCES attempt(id),
  ordinal INTEGER,
  kind TEXT NOT NULL,
  occurred_at INTEGER NOT NULL
);

-- 3. 故障中心、设备状态、双轨更新与安全设置
CREATE TABLE incident (
  id TEXT PRIMARY KEY,
  attempt_id TEXT REFERENCES attempt(id),
  update_id TEXT,
  category TEXT NOT NULL,
  severity TEXT NOT NULL,
  summary TEXT NOT NULL,
  evidence_path TEXT,
  created_at INTEGER NOT NULL,
  resolved_at INTEGER
);

CREATE TABLE device_state (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  state_version INTEGER NOT NULL DEFAULT 1,
  device_state TEXT NOT NULL,
  operation TEXT NOT NULL,
  operation_id TEXT,
  active_attempt_id TEXT,
  keep_alive INTEGER NOT NULL DEFAULT 0,
  grace_until INTEGER,
  reconnect_until INTEGER,
  updated_at INTEGER NOT NULL
);

CREATE TABLE update_candidate (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('maa', 'apk')),
  identity_hash TEXT NOT NULL,
  manifest_json TEXT NOT NULL,
  first_seen_at INTEGER NOT NULL,
  eligible_at INTEGER NOT NULL,
  status TEXT NOT NULL,
  previous_id TEXT,
  error TEXT,
  updated_at INTEGER NOT NULL
);

CREATE TABLE setting (
  key TEXT PRIMARY KEY,
  value_json TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE session (
  token_hash TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER
);

-- 关键唯一与调度索引
CREATE UNIQUE INDEX idx_run_occurrence ON run(schedule_id, entry_path, scheduled_at) WHERE schedule_id IS NOT NULL;
CREATE UNIQUE INDEX idx_run_request    ON run(request_key) WHERE request_key IS NOT NULL;
CREATE UNIQUE INDEX idx_attempt_no     ON attempt(run_id, attempt_no);
CREATE UNIQUE INDEX idx_single_active  ON attempt((1)) WHERE status IN ('preparing', 'running', 'cancelling');
CREATE UNIQUE INDEX idx_update_id      ON update_candidate(kind, identity_hash);
CREATE INDEX idx_runnable_queue        ON run(status, available_at, expires_at);
CREATE INDEX idx_active_incidents      ON incident(resolved_at, created_at);
```

---

## 4. 安全架构与网络拓扑

1. **访问路径**：推荐局域网直连 + **Tailscale VPN**；同时完整支持上游 HTTPS 反向代理（正确处理 `X-Forwarded-Proto`、WebSocket Upgrade 与安全 Cookie 属性）。
2. **鉴权与会话**：单用户强密码（Argon2id / bcrypt 哈希存盘）或初始化生成的 Access Key；登录成功下发 14 天 `HttpOnly + SameSite=Lax` 会话令牌（SQLite 仅存令牌哈希），支持登录失败频控与一键注销所有设备。
3. **底层封堵**：部署切换到位后，将 CT-B `docker-compose.yml` 中的 ADB `5555` 与 `ws-scrcpy` `8000` 端口全部收窄为 `127.0.0.1` 监听；所有投屏 HTTP 与 WebSocket 流量均经过 `maa-EZGUI` 鉴权反代（同时处理老版 `ws-scrcpy` 路径/WS 重写或升级看板友好镜像）。
4. **最小权限隔离**：`maa-ezgui` 以独立低权限系统用户运行，仅通过固定白名单受限 helper 执行 `docker start/stop` 指定容器等宿主机操作，不授予面板无限制 Docker Socket 权限。

---

## 5. CT-A 开发构建 → CT-B 实机测试与平滑迁移流水线

面板本体在 **CT-A** 开发、单测、编译打包，并一键发布至 **CT-B** 实机测试：

```text
CT-A (Dev & Build)
  1. pnpm --dir web typecheck && pnpm --dir web build
  2. go vet ./... && go test -race ./...
  3. CGO_ENABLED=0 GOOS=linux GOARCH=<target-arch> go build -trimpath -o dist/maa-ezgui ./cmd/maa-ezgui
  4. 生成 SHA-256 与 release manifest
        │
        ▼  make deploy HOST=panel.example.org
CT-B (Test & Prod)
  1. 上传至 /opt/maa-ezgui/releases/<ver>/ 并校验摘要与架构
  2. 请求运行中实例 drain（等待活跃任务与手操结束，绝不硬杀）
  3. 使用 SQLite 在线备份 API 备份 panel.db
  4. 原子替换 /opt/maa-ezgui/current 软链 + systemctl restart maa-ezgui
  5. 检查 /health/live 与 /health/ready（不唤醒休眠中的 Redroid）
  6. 探针失败则自动回滚至上一版本软链（要求测试期数据库迁移保持向后兼容增量化）
```

### CT-B 零中断接管四阶段

| 阶段 | 旧脚本（`run-daily.sh` + 旧 timer） | `maa-EZGUI` |
| :--- | :--- | :--- |
| **1. 影子模式** | 保持唯一权威 | 只读接入、验证面板鉴权/投屏/排程展开与隔离 `--dry-run` |
| **2. 手动试点** | 试点期间临时暂停 | 复制 `bili_daily.toml` 执行 1 次受控手动试跑并验证步骤条与 5 分钟关机 |
| **3. 正式切换** | 确认无运行中任务后禁用旧 timer | 在面板应用生效序列，收窄 `5555/8000` 至 `127.0.0.1` |
| **4. 稳定观察 / 回退** | 保留原脚本、原 TOML 与历史日志不删 | 如遇异常先等待空闲并停止面板服务，再回退旧体系 |

---

## 6. 里程碑规划与验收门禁

### 开发里程碑

- **Milestone 1（核心底座与后端骨架）**：Go 项目初始化、SQLite Schema 与迁移、鉴权会话与频控、Device Coordinator（隐藏锁 + 5m 宽限状态机）、`maa-cli` 冻结执行器与 `MAA_LOG=info` 实时步骤解析、OOP 任务编译器与排程展开。
- **Milestone 2（Vue 3 前端与沉浸式投屏）**：`contracts/` 契约生成、Design Tokens + 类 Zashboard 左侧栏/移动底栏骨架、总览（状态条 + 打开游戏/打开屏幕 + 桌面 MAA 式一键长草临时清单 + 最近战报）、屏幕页（`ws-scrcpy` 鉴权反代 + 实时步骤条 + 协同接管 + 退出按钮）、任务与排程页（单次/日/周/额外 + 声明式表单/原始 TOML 双视图）。
- **Milestone 3（故障中心与设置内双轨更新）**：三层黑匣子抢救与故障中心页面、实时 SSE 日志流、设置页内的 MAA 冻结包更新/1h 延迟/回滚 + B 服 APK 流式验真覆盖安装即删事务 + 节点能力诊断与通知 Webhook。
- **Milestone 4（CT-A 打包部署与 CT-B 实机联调）**：`Makefile` 一键构建部署回滚脚本、CT-B 影子验证 → 手动试点 → 端口收窄与正式切换、编写 AI Schema 维护 CI 校验脚本。

### 无人值守上线前强制验收门禁（9 项必测）

1. **离线冻结测试**：断外网且清空 ETag 缓存执行 `--dry-run` 与 `run`，零外网请求且不修改当前 Bundle；
2. **重复步骤测试**：同一单次任务包含两个 `Fight` 步骤时，生成两条独立且按序推进的 `step_result`；
3. **299 秒宽限竞态测试**：退出屏幕后第 299 秒重连，旧关机定时器必须被 `state_version` 栅栏拦截；
4. **手操让路测试**：手动玩游戏期间定时任务到点静默排队，退出屏幕后在窗口内自动补跑；
5. **排程去重测试**：并发多次触发 `enqueue` 与服务重启，同一时间槽仅产生 1 条 `run`；
6. **崩溃边界测试**：预启动崩溃自动有限重试；进入实质局内步骤后崩溃不盲目重刷并完整落盘三层证据；
7. **MAA 原子切换与回滚测试**：模拟软链切换前后异常重启，可恢复到单一完整版本，手动回滚后 1 小时内不自动重新升回被拒版本；
8. **APK 负向拒绝与清理测试**：包名/签名/ABI 错误、截断下载或降级包均拒绝安装，且 `apk-staging/` 无任何残留文件；
9. **部署回滚测试**：模拟健康检查失败，自动回退上一版二进制且原有 `bili_daily.toml` 与日志零损。
