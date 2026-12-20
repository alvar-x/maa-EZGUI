# 扩展中心

从侧栏或移动端底栏打开「扩展」。切换卡片保留本页草稿，离开页面前请导出或保存。选择卡片不会创建任务、启动设备或操作游戏。

「试编译」只解析任务配置。作业和排班在试编译、保存或运行时会在「设置 → MAA 文件管理」写入 JSON 副本，任务引用该文件，删除后可能无法运行。「保存为单次任务」不修改生效序列。「运行一次」需确认，经过现有日历检查、队列和设备仲裁。请提前准备好游戏界面，结束手操占用后再运行。模拟模式不连接游戏，不能产生识别数据。

## 五项工具

- **作业站** 支持普通单份作业编号、`maa://12345`、`prts://12345`、本地文件、粘贴 JSON 和文件管理根目录。点击获取时，服务端向作业站发送编号。检查关卡、干员组、技能和行动后再使用。自动编队默认关闭。暂不解析作业集和保全派驻专用格式。
- **基建排班** 可增删或复制方案，设置房间与干员、跳过、自动填充和产物。空房间请显式跳过，避免后续房间序号前移。导入保留额外字段，校验基础结构、人数和时段，不核实账号拥有的干员或实际基建布局。时间按北京时间精确到分钟，跨夜可用，起止都包含。点击「匹配当前时段」选班。maa-cli 不按 period 自动轮换，任务使用模式 10000 和选中方案的零基 plan_index。自动轮班请分别保存各班，再在任务与排程中设定时间。
- **仓库与干员** 从游戏主界面分别运行 Depot、OperBox。可在最近 50 次运行中选择对应记录，筛选并导出材料 ID 到数量的 JSON 映射或已拥有干员数组。保留核心原始练度字段。识别结果依赖日志留存。
- **公招助手** 在公招标签选择页使用 Recruit，次数为 0，关闭刷新和设时，点选和确认列表均为空。也可手选最多五项。按当前国服资源计算最多三个标签的组合，六星要求高级资深干员。结果不考虑掉签概率。
- **活动小游戏** 从当前基础资源 tasks/MiniGame 读取 MiniGame@…@Begin，交给 Custom 的 task_names。先按资源说明进入对应界面。活动开放时间、插件支持、额外配置和道具消耗需自行核对。没有可用入口时不会生成示例任务。

## 本地验证与数据来源

在仓库根目录执行 `make verify-gate`、`make build`。Node 22.18+ 可执行 `node --experimental-strip-types --test web/tests/extensions.test.mjs`。真实 CLI 测试要求本地已有 maa 和配套资源，使用隔离配置与 --dry-run。通过试编译不能证明游戏内可执行。

[maa-cli 0.7.8 回调](https://github.com/MaaAssistantArknights/maa-cli/blob/v0.7.8/crates/maa-cli/src/run/callback/mod.rs) 将 Depot 和 OperBox 按页打印为多行 JSON，RecruitResult 输出星级和标签。服务读取最新尝试的原始标准输出和错误输出，仅使用 done 为真的 DepotInfo.data 和 OperBoxInfo.own_opers，以及最后一次 RecruitResult 的标签。不同版本、日志缺失、截断或缺少最终回调可能没有结果。识别回归测试使用构造日志。材料名称和公招组合取自当前基础资源 item_index.json、recruitment.json，历史结果也使用当前名称表。未合并热更新覆盖层。

作业站按 [maa-cli 作业预设](https://github.com/MaaAssistantArknights/maa-cli/blob/v0.7.8/crates/maa-cli/src/run/preset/copilot.rs) 请求固定站点。离线时可直接导入 JSON。

## 本地头像与材料图标

仓库、干员练度和公招候选按 ID 懒加载当前基础资源中的图片。接口要求面板登录，只读取 battle_data.json 中的干员与 item_index.json 中的物品。医疗阿米娅缺少独立图片时使用基础头像。材料图仅将与边缘连通的纯黑背景转透明，磁盘上的识别模板保持原样。缺图显示通用占位，不影响筛选和 JSON 导出。没有额外下载或外部图床。

切换资源包或回滚后，重新打开扩展页可刷新名称和图片。浏览器通过 ETag 校验资源目录和文件内容。已安装完整资源的开发环境可运行 `CHECK_MAA_ICONS=1 go test -count=1 -v ./internal/api -run TestInstalledIcons` 离线逐项核对，资源不完整时该检查会列出缺失 ID。详见[图标来源调查](GAME-ICONS-RESEARCH.md)。
