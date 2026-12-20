# MAA：项目关系与 Linux 接入

**MaaAssistantArknights（MAA）** 是《明日方舟》日常自动化项目，提供刷关、基建管理等功能。**MaaCore** 是执行这些任务的核心库，Linux 下使用 `libMaaCore.so`，运行时还需配套资源。[项目主页](https://maa.plus/) · [Linux 手册](https://docs.maa.plus/zh-cn/manual/device/linux.html) · [核心与资源](https://docs.maa.plus/zh-cn/manual/cli/install.html)

**maa-cli** 是命令行前端。通过 ADB 接入时，调用链是 `脚本 → maa-cli（maa）→ MaaCore → ADB → Android 设备或模拟器`。只需从脚本或定时任务运行现成的方舟任务，优先选它。[CLI 用法](https://docs.maa.plus/zh-cn/manual/cli/usage.html) · [连接配置](https://docs.maa.plus/zh-cn/manual/cli/config.html)

**MaaFramework** 是独立的图像识别黑盒自动化框架，不是上述调用链中需要另装的一层。若要为其他应用自行定义识别条件、操作和任务流程，可选它的 Pipeline；要复用方舟任务则选 MaaCore 或其前端。[框架与 Pipeline](https://github.com/MaaXYZ/MaaFramework) · [maa-cli 依赖](https://docs.maa.plus/zh-cn/manual/cli/install.html)

## Linux 接入

- **命令行运行**：安装官方预编译的 maa-cli 后，用 `maa install` 安装核心和资源（Nix 已带核心，跳过此步）。用 `adb devices` 确认目标设备，必要时通过 `maa init` 配置 ADB 路径和设备地址。国服官服可用 `maa startup Official` 验证能否进入游戏主界面。[安装](https://docs.maa.plus/zh-cn/manual/cli/install.html) · [设备连接](https://docs.maa.plus/zh-cn/manual/device/linux.html) · [命令说明](https://docs.maa.plus/zh-cn/manual/cli/usage.html)
- **程序内集成**：需要自行管理任务队列、接收回调时，可绕过 CLI，下载对应架构的 Linux 动态库及配套资源，按官方 Python 示例 `sample.py` 加载资源、创建实例、连接设备、追加任务并启动执行。[Linux 示例](https://docs.maa.plus/zh-cn/manual/device/linux.html) · [集成协议](https://docs.maa.plus/zh-cn/protocol/)

## 如何验证无人值守任务

1. **检查配置**：假设已定义名为 `daily` 的任务，运行 `maa run daily --dry-run`，核对条件筛选后实际要执行的任务和参数。此步骤不连接设备，不能验证截图、点击或游戏登录。[CLI 用法](https://docs.maa.plus/zh-cn/manual/cli/usage.html) · [执行流程](https://github.com/MaaAssistantArknights/maa-cli/blob/main/crates/maa-cli/src/run/mod.rs)
2. **检查执行结果**：实际运行 `maa run daily` 时保留退出码和任务总结。CLI 会将 `TaskChainError` 标记为核心错误，但并非每个子任务错误都会触发该标记。若目标是确认刷够指定次数，还要核对总结里的实际战斗次数，不能只看进程是否正常退出。[回调处理](https://github.com/MaaAssistantArknights/maa-cli/blob/main/crates/maa-cli/src/run/callback/mod.rs) · [任务总结](https://docs.maa.plus/zh-cn/manual/cli/usage.html)
