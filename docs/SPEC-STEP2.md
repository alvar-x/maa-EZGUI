# maa-EZGUI Step 2 架构与前后端接口契约（SPEC-STEP2）

> 本文件锁定 Step 2（2A 序列级多块首尾循环 + 90 天日期排班 & PRTS 活动同步；2B M3 双轨更新中心 + 三层黑匣子详情；2C M4 本地打包部署与 9 项验收门禁）的精确数据契约与并发边界。前后端严格按本契约并行实现，严禁擅自更改字段名。
>
> **安全红线**：本阶段仅在本地（CT-A）开发、测试与本地 staging 验证，**严禁触碰 CT-B (`198.51.100.10`) 任何文件、容器、端口或 systemd timer**。

---

## 一、2A：序列级多块循环、90 天日期排班与 PRTS 活动同步

### 1.1 序列级生命周期语义（`ActiveSequence.RepeatMode`）

- `ActiveSequence.repeatMode` 取值：`"loop"` | `"once"` | `"once_remove"`（缺省 `"loop"`）。
- 序列中所有块按 `position` 串行接力执行（块 1 → 块 2 → … → 块 N），每个块本身执行一个有界周期：
  - `single`：在其首个符合条件的触发时刻后 1ms 交棒；
  - `daily`：占 1 个本地自然日（到次日 `00:00` 交棒）；
  - `weekly`：占 7 个本地自然日（或按裁剪后的跨度交棒）；
  - `date_schedule`：占 `[startDate, endDate]` 闭区间（到 `endDate + 1 天 00:00` 交棒），且为**一次性排班块**。
- 末块完成后按序列级 `repeatMode` 裁决：
  - `loop`：
    - 若序列中含已到期的 `date_schedule` 块，先将其在 `date_schedule_instance` 标为 `consumed = 1` 并从序列中自动移除；
    - 若仍有可复用块（`single`/`daily`/`weekly`），整个序列自动回卷到块 1 开启下一轮循环（`Preview` 投影覆盖整个 7 天预览窗口，支持跨轮次展示；`ExpandActiveSequence` 推进锚点并重置块状态以便无缝接力）；
  - `once`：末块完成后全部块标为 `completed` 保留展示，不再产生新运行；
  - `once_remove`：末块完成后清空 `sequence_block`（`blocks = []`），相关 `date_schedule` 标为 `consumed = 1`。
- 兼容说明：若旧客户端/旧测试仅设置了单块级 `block.RepeatMode` 而未设置 `ActiveSequence.RepeatMode`（空字符串）：
  - 当各块存在显式不同 `block.RepeatMode`（如混合 `once_remove` + `once` + `loop`）且 `seq.RepeatMode == ""` 时，兼容原有逐块语义；
  - 当 `seq.RepeatMode` 显式设为 `loop`/`once`/`once_remove`（前端 Step 1/2 统一传序列级 `repeatMode`）时，严格按上述**序列级多块首尾接力循环**语义执行！

### 1.2 日期排班数据模型与 API

#### `DateScheduleEntry`（存入 `date_schedule_instance.entries_json`）

```json
{
  "id": "dse-1",
  "date": "2026-12-16",
  "endDate": "2026-12-21",
  "kind": "single | daily | weekly",
  "taskId": "task-xxx",
  "dailyPlanId": "plan-daily-xxx",
  "weeklyPlanId": "plan-weekly-xxx",
  "localTime": "08:00",
  "weekday": 1,
  "removedDates": ["2026-12-18"],
  "override": {
    "insertedTasks": [{ "id": "ins-1", "taskId": "task-yyy", "localTime": "12:00" }],
    "compositeTasks": [{ "id": "cmp-1", "taskId": "task-zzz", "localTime": "20:00" }],
    "timeOverrides": { "entry-daily-0730": "08:15" },
    "trimmedWeekdays": [1, 2, 4, 5],
    "displayName": "活动期间日任务"
  },
  "dayOverrides": {
    "2026-12-16": {
      "insertedTasks": [{ "id": "ins-2", "taskId": "task-yyy", "localTime": "14:00" }],
      "timeOverrides": { "entry-daily-0730": "08:30" }
    }
  },
  "colorRatio": 0.25
}
```

- 兼容旧字段：若 `date == ""` 但有 `taskId` + `localTime`（及可选 `weekday`），沿用旧版按 `[startDate, endDate]` 每日/按星期展开逻辑。
- 新版按具体日期展开：
  - `kind == "single"`：在 `date` 当天按 `localTime`（及 `override.compositeTasks`）展开；
  - `kind == "daily"`：在 `date` 当天按引用日计划展开，叠加 `override.timeOverrides` 和 `override.insertedTasks`；
  - `kind == "weekly"`：在 `[date, endDate]`（若 `endDate == ""` 默认最多 `date + 6 天`）逐日展开：跳过 `removedDates` 与不在 `override.trimmedWeekdays`（若非空）中的星期，并叠加对应日期的 `dayOverrides[YYYY-MM-DD]`。
- 单日内同分钟冲突校验：创建时按实际日期校验是否存在同日同分钟冲突，冲突返回 `400` 与具体空闲时段建议。

#### REST API

1. **`POST /api/v1/date-schedules`**
   - 请求体：
     ```json
     {
       "name": "日期排班",
       "startDate": "2026-12-16",
       "endDate": "2026-12-22",
       "entries": [ ...DateScheduleEntry ]
     }
     ```
   - 校验：`name` 为空时默认 `"日期排班"`；`startDate <= endDate`；跨度不超过 90 天（`endDate <= today + 90d`）；至少 1 条有效排班项；所有引用 `taskId`/`dailyPlanId`/`weeklyPlanId` 存在且无同日同分钟冲突。
   - 响应 `201 Created`：
     ```json
     {
       "id": "dsched-xxxxxxxx",
       "name": "日期排班",
       "startDate": "2026-12-16",
       "endDate": "2026-12-22",
       "entries": [...],
       "consumed": false,
       "createdAt": 1797375209000
     }
     ```
2. **`GET /api/v1/date-schedules/{id}`**
   - 响应 `200 OK`：返回上述 `DateScheduleInstance` JSON；不存在返回 `404`。
3. **一次性消费保护（`PUT /api/v1/sequence`）**：
   - 若请求中的 `date_schedule` 块引用的 `refId` 已被 `consumed == 1` 且不在当前已保存序列中，拒绝返回 `409 Conflict`。
   - 同一 `date_schedule` `refId` 不允许在单次序列中重复出现。

### 1.3 独占期双端严格仲裁

- 当 `sequence.Engine` 存在活跃 `date_schedule` 块（`ExclusiveWindow != nil && ExclusiveWindow.Active && ExclusiveWindow.Kind == "date_schedule"`）：
  1. `sequence.Engine` 在独占期 `[start, end)` 内**只展开该 `date_schedule` 块的触发点**；独占期结束后绝不补跑被跳过时段的其他排程。
  2. `coordinator.Drain()` 通过注入的 `ExclusiveWindowChecker` 仲裁：
     - 独占期活跃期间，属于该独占块（`entry_path` 以 `"seq:" + exclusive.BlockID + "/"` 开头）的定时任务正常执行；
     - 其他来源的定时任务（旧 `schedule` 或非当前独占块的 `seq:` 运行）在独占期内**直接标为 `expired`（不执行、不补跑）**；
     - **绝不阻断**用户手动 `OpenGame` / `OpenScreen` / `OpenVM` / `ShutdownVM` / 音量 / 文件传输；
     - `POST /api/v1/runs/ephemeral` 与 `POST /api/v1/runs/manual` 支持可选布尔字段 `"force": true`：当独占期活跃且 `force != true` 时返回 `409 Conflict`（含 `{"error": "exclusive_window_active", "exclusiveWindow": ...}`），用户前端二次确认传 `force: true` 时允许入队执行。

### 1.4 PRTS 活动日历 API

- **`GET /api/v1/prts/events?days=90&refresh=0`**
  - 只读抓取 PRTS Wiki 活动日历（遵循 `panel.settings.updateProxyUrl`，超时 8s，默认内存/SQLite 缓存 6 小时，`refresh=1` 强制拉取），截取 `[today, today+days]`（`days` 限制 `1..90`，默认 `90`）。
  - 网络失败或离线时自动回退至最近缓存（`source: "cache", stale: true`）；若无缓存则回退至内置明日方舟周期参考事件（`source: "fallback", stale: true`），**永不返回 500 阻断排班页面**。
  - 响应 `200 OK`：
    ```json
    {
      "events": [
        {
          "id": "prts-...",
          "title": "活动标题",
          "category": "sidestory | vignette | cc | rerun | banner | maintenance | other",
          "startDate": "2026-12-16",
          "endDate": "2026-12-30",
          "color": "blue | amber | emerald | violet | rose | slate",
          "status": "active | planned | ended",
          "url": "https://prts.wiki/w/..."
        }
      ],
      "source": "live | cache | fallback",
      "fetchedAt": 1797375209000,
      "stale": false,
      "error": ""
    }
    ```

---

## 二、2B：M3 双轨更新中心 & 三层故障黑匣子

### 2.1 双轨更新中心 API（`internal/update/`）

1. **`GET /api/v1/updates/status`**
   - 响应 `200 OK`：
     ```json
     {
       "maa": {
         "kind": "maa",
         "autoUpdate": true,
         "delaySec": 3600,
         "currentVersion": "system",
         "previousVersion": "",
         "canRollback": false,
         "status": "idle | discovered | observing | downloading | verifying | ready | activating | active | failed | rolled_back",
         "candidate": {
           "id": "upd-...",
           "version": "v0.7.9",
           "identityHash": "sha256:...",
           "firstSeenAt": 1797375209000,
           "eligibleAt": 1797378809000,
           "status": "observing",
           "error": ""
         },
         "skippedVersions": [],
         "lastCheckedAt": 1797375209000,
         "lastError": ""
       },
       "apk": {
         "kind": "apk",
         "autoUpdate": true,
         "delaySec": 3600,
         "packageName": "com.hypergryph.arknights.bilibili",
         "installedVersionCode": 0,
         "installedVersionName": "",
         "status": "idle | discovered | observing | streaming | verifying | installing | active | failed",
         "candidate": null,
         "lastCheckedAt": 1797375209000,
         "lastError": ""
       },
       "history": [
         {
           "id": "upd-...",
           "kind": "maa | apk",
           "version": "v0.7.9",
           "status": "active | failed | rolled_back",
           "error": "",
           "updatedAt": 1797375209000
         }
       ]
     }
     ```
2. **`POST /api/v1/updates/maa/check`** → 立即检查 MAA 更新，返回最新 `UpdateStatusSnapshot`。
3. **`POST /api/v1/updates/maa/apply`** → 立即跳过 1h 观察期执行 MAA 下载 + 全量 `--dry-run` 预检 + 空闲原子软链切换（保留 1 版），返回最新 `UpdateStatusSnapshot`。
4. **`POST /api/v1/updates/maa/rollback`** → 立即回滚到上一保留版本并将被回滚版本加入自动跳过列表，返回最新 `UpdateStatusSnapshot`。
5. **`POST /api/v1/updates/apk/check`** → 立即检查 B 服 APK 元数据，返回最新 `UpdateStatusSnapshot`。
6. **`POST /api/v1/updates/apk/apply`** → 立即执行 B 服 APK 白名单域名流式下载 + 证书/包名/`arm64-v8a`/`versionCode` 严格校验 + `adb install -r` 覆盖安装 + 无条件删除临时包，返回最新 `UpdateStatusSnapshot`。
7. SSE 事件：所有状态变化通过 `SSEHub.Publish("update.status_changed", snapshot)` 实时广播。

### 2.2 三层黑匣子故障详情 API

1. **`GET /api/v1/incidents/{incidentId}`**
   - 响应 `200 OK`：
     ```json
     {
       "incident": { "...domain.Incident" },
       "attempt": { "...domain.Attempt or null" },
       "steps": [ "...[]domain.StepResult" ],
       "interventions": [ "...[]domain.Intervention" ],
       "meta": { "...parsed meta.json or null" },
       "maa": {
         "stdout": "...",
         "stderr": "...",
         "inputToml": "...",
         "truncated": false
       },
       "android": {
         "logcat": "...",
         "truncated": false
       },
       "visual": {
         "hasScreenshot": true,
         "screenshotUrl": "/api/v1/incidents/inc-xxx/screenshot"
       }
     }
     ```
2. **`GET /api/v1/incidents/{incidentId}/screenshot`**
   - 仅允许读取位于受管 `AttemptsDir` 下的 `failure.png`（严格规范路径并防符号链接/路径穿越），返回 `Content-Type: image/png`；无截图返回 `404`。

---

## 三、2C：M4 本地打包、部署与 9 项验收门禁

- `Makefile`：`web` / `test` / `build` / `verify-gate` / `deploy`（强校验 `CONFIRM_DEPLOY=1` 防误推）/ `rollback`。
- `deploy/`：`maa-ezgui.service`、`maa-ezgui-docker-helper.sh`、`sudoers.d-maa-ezgui`、`backup-db.sh`、`deploy.sh`（支持 `LOCAL_STAGING_DIR` 本地演练与自动回滚测试）、`verify-schemas.sh`、`README.md`。
- `cmd/maa-ezgui/main.go` 新增 `backup --dest <path>` 子命令调用 `store.BackupOnline`。
- `internal/acceptance/gates_test.go` 自动化验证 `docs/ARCHITECTURE.md` 全部 9 项强制验收门禁。
