# PVE LXC 的 Binder 透传调研

目标是在已有 Debian LXC 内继续通过 Docker 按需运行 Redroid 13。以下结论来自源码和文档，尚未在测试宿主机验证。

## 可参考的实现

- [kanthai/line-mcp 的宿主机安装器](https://github.com/kanthai/line-mcp/blob/88b72988e480d9f2a7db04093b99ae4498399d08/setup/00-proxmox-host.sh)（[MIT](https://github.com/kanthai/line-mcp/blob/88b72988e480d9f2a7db04093b99ae4498399d08/LICENSE)）最接近现有部署。它要求特权 LXC，设置 nesting、keyctl 并可透传 GPU。[作者验证的环境](https://github.com/kanthai/line-mcp/blob/88b72988e480d9f2a7db04093b99ae4498399d08/proxmox/README.md)使用 Android 12。[开机服务](https://github.com/kanthai/line-mcp/blob/88b72988e480d9f2a7db04093b99ae4498399d08/proxmox/redroid-binder.service)会启动 Redroid，[分配脚本](https://github.com/kanthai/line-mcp/blob/88b72988e480d9f2a7db04093b99ae4498399d08/proxmox/redroid-binder-alloc)按主设备号放行全部次设备。可借鉴动态识别和预演机制，直接安装会改变面板按需开机行为。
- [hqw700/redroid-pve](https://github.com/hqw700/redroid-pve/blob/7031a2e99bd793e2a8ccca9a124803c39c3d5df2/README.md#L150-L151)（[Apache-2.0](https://github.com/hqw700/redroid-pve/blob/7031a2e99bd793e2a8ccca9a124803c39c3d5df2/LICENSE)）让 Android 13 直接作为非特权 LXC 运行，修改 Android 初始化逻辑以支持私有 BinderFS。可参考[宿主机检测与模块持久化](https://github.com/hqw700/redroid-pve/blob/7031a2e99bd793e2a8ccca9a124803c39c3d5df2/deploy/pve-configure-redroid.py#L78-L104)。这不能证明现有 Docker 镜像能在非特权 LXC 内运行。
- [Waydroid 的驱动辅助代码](https://github.com/waydroid/waydroid/blob/c75abd082a028ab58d0cba1d450ebe919dde8dc0/tools/helpers/drivers.py#L60-L65)展示了通过 Python 调用 BINDER_CTL_ADD 分配节点。[本项目引导脚本](../deploy/bootstrap.sh)已有同类示例。

## 推荐验证顺序

1. 先在独立测试 CT 验证按 CT 分配私有 BinderFS，仅绑定三个数据节点，保留[现有 Compose 目标路径](../deploy/docker-compose.yml)。[Linux 文档](https://docs.kernel.org/admin-guide/binderfs.html)说明每个挂载实例独立，分配时返回动态设备号。重启后应在 CT 启动前核对实际设备号和授权。
2. 优先试原节点绑定挂载。[PVE 设备透传实现](https://github.com/proxmox/pve-container/blob/045dd6d6a753f58cd5467d2be84f5d72325fdb78/src/PVE/LXC.pm#L1992-L2015)会使用 mknod 重建设备节点，而 [Linux 6.12 BinderFS](https://github.com/torvalds/linux/blob/v6.12/drivers/android/binderfs.c#L155-L161) 给原 inode 设置专用文件操作，[打开设备时](https://github.com/torvalds/linux/blob/v6.12/drivers/android/binder.c#L6000-L6008)还会读取私有数据。不能仅凭设备号相同或节点存在判定可用，应在目标内核验证实际访问及 Android 启动。
3. 检查非特权 CT 的 UID 映射、设备权限和嵌套 Docker。先测软件渲染，再单测 DRI。验证宿主机重启、CT 单独重启、两个 CT 隔离及回退。宿主机只准备设备，Redroid 仍由面板按需启动。若非特权模式失败，记录具体原因，不自动改成特权容器。
