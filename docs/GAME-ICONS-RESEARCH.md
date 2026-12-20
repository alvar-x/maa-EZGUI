# 扩展中心的干员头像和材料图标

2026-12-19 调查记录。建议首版直接读取当前 MAA 基础资源，跟随面板已有的 MAA 更新和回滚。无需新增用户安装步骤、定时下载器或独立素材包。后续已接入[扩展中心](EXTENSIONS.md)，下文保留调查时的资源盘点。

## PC 版如何取图

核对了 [MAA 源码快照](https://github.com/MaaAssistantArknights/MaaAssistantArknights/tree/fb76febb49887b1317324531f343e1a4dfa9a1e2)。[maa-cli 安装文档](https://github.com/MaaAssistantArknights/maa-cli/blob/v0.7.8/crates/maa-cli/docs/zh-CN/install.md)区分命令行程序和 MaaCore 及资源。只安装 CLI 不能保证素材存在。

- [OperAvatarHelper](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/fb76febb49887b1317324531f343e1a4dfa9a1e2/src/MaaWpfGui/Helper/OperAvatarHelper.cs#L243) 按干员 ID 读取 `resource/template/avatar/<id>.png`，找不到再试[升变映射](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/fb76febb49887b1317324531f343e1a4dfa9a1e2/src/MaaWpfGui/Helper/DataHelper.cs)。职业标记也有本地模板。不要把不同干员按同名合并。
- [ItemListHelper](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/fb76febb49887b1317324531f343e1a4dfa9a1e2/src/MaaWpfGui/Helper/ItemListHelper.cs#L128) 按物品 ID 读取 `resource/template/items/<id>.png`，显示时将黑底转成透明。建议仅处理显示副本，保留图内黑色细节，禁止覆盖识别模板。
- [资源生成脚本](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/fb76febb49887b1317324531f343e1a4dfa9a1e2/tools/ResourceUpdater/clone_data_repo.sh)从社区仓库取头像和道具等素材。[ResourceUpdater](https://github.com/MaaAssistantArknights/MaaAssistantArknights/blob/fb76febb49887b1317324531f343e1a4dfa9a1e2/tools/ResourceUpdater/main.cpp#L1366)生成头像，并将上游物品 iconId 映射为 MAA 物品 ID 文件名。

## Linux 本地只读抽查

本机 maa-cli 0.7.8，基础资源 version.json 的 last_updated 为 2026-12-09 11:41:06.000。以下为单个版本的盘点，不保证其他版本、渠道或未来资源包的覆盖率。

- battle_data.json 中 473 个 char_ 条目，472 张对应的 120×120 RGBA 头像。唯一缺图是医疗阿米娅 char_1037_amiya3，按 PC 版映射回 char_002_amiya 后可覆盖此样本全部条目。条目数包含形态。
- 498 张物品 PNG，item_index.json 列出的 492 项全部有图。固源岩 30012 为 105×105 RGB 黑底，尺寸不能一概写死。
- 本地热更新目录和 [MaaResource 仓库快照](https://github.com/MaaAssistantArknights/MaaResource/tree/34a33699c37b21bf1e698902a1dc8a8df1db0bc7/resource/template)均有物品图，未见 avatar 目录。仅执行热更新不能保证获得新头像。未实测远程部署环境、游戏识别或跨版本升级。

## 新角色与离线行为

1. 复用 [ResourceDir](../internal/maa/cli.go) 和[扩展中心](EXTENSIONS.md)的基础资源选择方式。取同一版本的名称表、ID 和图标。上游补图且本机切到含图的新 MAA 包后自动显示，无需发面板新版。冻结更新时保持当前版本。
2. 仅经鉴权同源接口按需提供图片。只接受已知类型和索引内的 ID，限定目录、文件类型和大小，拒绝路径输入。使用资源版本标识和文件校验标记失效缓存，切换或回滚后重新查找，缺图不永久缓存。
3. 缺图显示名称或 ID 和通用 SVG 占位，保留数量与练度，导出不依赖图像。优先覆盖仓库、干员和公招。首轮验证包括缺图、升变、浅深主题、无网、版本切换和回滚。

## 备选来源与权限

- [ArknightsGameResource](https://github.com/yuanyan3060/ArknightsGameResource) 提供 version、avatar、item、profession 等，也是 MAA 国服资源生成来源。其声明静态素材版权归鹰角，仅用于学习交流。若长期缺图，优先评估这一来源。代码许可不能代替游戏美术授权。
- [ArknightsGameData](https://github.com/Kengxxiao/ArknightsGameData) 可补查表格与 ID。旧 [ArknightsAssets](https://github.com/ArknightsAssets/ArknightsAssets/tree/cn) 已退役，迁至 [ArknightsAssets2](https://github.com/ArknightsAssets/ArknightsAssets2/tree/cn)，路径发生变化。暂不依赖其目录结构。
- [PRTS 图片查询](https://prts.wiki/api.php?action=query&titles=File:头像_阿米娅.png&prop=imageinfo&iiprop=url%7Csize&format=json)实测可获取 180×180 阿米娅头像。名称映射、变体、联网和站点使用条件需另行处理。[站点许可](https://prts.wiki/api.php?action=query&meta=siteinfo&siprop=rightsinfo&format=json)为 CC BY-NC-SA 4.0，不能据此推断每张游戏图片均可再分发。
- 首版不默认外连、热链或随面板再分发游戏图。若后续需要托管、批量抓取或发布素材，需先核实相应许可及站点规则。
