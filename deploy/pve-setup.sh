#!/usr/bin/env bash
# Run on the PVE host. Only the operator starts the second installer inside the CT.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
src=$(cd -- "$(dirname -- "${BASH_SOURCE[0]:-$0}")" && pwd -P)
die() { echo "PVE 安装中止：$*" >&2; exit 1; }
usage() {
  cat <<'HELP'
bash pve-setup.sh [--create | --ctid ID] [--dry-run] [--yes]
  --create          新建特权 Debian 12 CT（默认），可同时指定 --ctid
  --ctid ID         适配已停止的 Debian / Ubuntu CT，保留特权类型
  --hostname NAME   新建 CT 的主机名，默认 maa-ezgui-<CTID>
  --storage ID      CT 磁盘存储，默认优先 local-lvm
  --templates ID    模板存储，默认优先 local
  --bridge NAME     网桥，默认 vmbr0，使用 DHCP
  --cores N --memory MiB --disk GiB   新建默认 4 核、6144 MiB、40 GiB
  --gpu renderD128  可选，仅映射指定的 DRI 渲染节点
  --local           使用完整的本地 amd64 解压包或已构建的源码目录
  --repo OWNER/REPO --release TAG     独立下载入口，默认 latest
  --rollback --ctid ID   撤销本脚本的设备和功能设置，保留 CT 与数据
  --dry-run         仅输出计划，不下载或修改系统
  新建时逐项询问未指定的资源，回车或 yes 保留默认，输入数字修改。
  --yes             跳过资源询问并确认执行
HELP
}
unset cores memory disk token
id='' hostname='' storage='' templates='' bridge=vmbr0 gpu=''
repo=alvar-x/maa-EZGUI release=latest
create=0 purge=0 undo=0 dry=0 yes=0 local_files=0
while (($#)); do
  case $1 in
    --help|-h) usage; exit 0 ;;
    --local) local_files=1 ;;
    --create) create=1 ;;
    --rollback) undo=1 ;;
    --purge-ct) purge=1 ;;
    --dry-run) dry=1 ;;
    --yes|-y) yes=1 ;;
    --ctid|--hostname|--storage|--templates|--bridge|--cores|--memory|--disk|--gpu|--repo|--release)
      (($# >= 2)) && [[ -n $2 && $2 != -* ]] || die "缺少 $1 参数"
      if [[ $1 == --ctid ]]; then id=$2; else printf -v "${1#--}" '%s' "$2"; fi
      shift ;;
    *) die "未知参数 $1" ;;
  esac
  shift
done
((!purge || undo)) || die '销毁需使用 pve-rollback.sh --purge-ct'
if ((undo)); then [[ -n $id && $create == 0 && -z $gpu ]] || die '回退需单独指定 --ctid'; fi
if [[ -z $id ]] && ((!dry && !yes && !create)); then
  read -r -p '已有且已关机的 CT 编号（直接回车新建特权 Debian 12）：' id || die '输入中断，已取消'
fi
[[ -n $id ]] || create=1
[[ -z $id || $id =~ ^[1-9][0-9]{2,8}$ ]] || die 'CTID 应为 100 到 999999999'
[[ $bridge =~ ^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$ ]] || die '无效的网桥名称'
for item in "$storage" "$templates"; do
  [[ -z $item || $item =~ ^[a-zA-Z][a-zA-Z0-9_.-]*$ ]] || die '无效的存储名'
done
resource() {
  local name=$1 label=$2 default=$3 value
  if [[ -v $name ]]; then
    [[ ${!name} =~ ^[1-9][0-9]{0,6}$ ]] || die "$label 必须为 1 至 7 位正整数"
    return
  fi
  value=$default
  if ((create && !dry && !yes)); then
    while true; do
      read -r -p "$label [$default]（回车或 yes 保留，输入数字修改）： " value || die '输入中断，已取消'
      case ${value,,} in
        ''|y|yes) value=$default; break ;;
      esac
      [[ $value =~ ^[1-9][0-9]{0,6}$ ]] && break
      echo '请输入 1 至 7 位正整数，不带单位。' >&2
    done
  fi
  printf -v "$name" '%s' "$value"
}
[[ -z $gpu || $gpu =~ ^renderD[0-9]{1,4}$ ]] || die '请指定 renderD 节点名'
[[ $repo =~ ^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_][A-Za-z0-9_.-]*$ && $release =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]] || die '无效的发布源'
valid_hostname() {
  [[ $1 =~ ^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$ ]]
}
if [[ -n $hostname ]]; then
  ((create)) || die '--hostname 仅用于新建 CT，请同时指定 --create'
  valid_hostname "$hostname" || die '主机名需为 1 至 63 位字母、数字或连字符，首尾不能用连字符'
fi
if ((create && !dry && !yes)); then
  while [[ -z $id ]]; do
    read -r -p '新 CT 编号 [自动分配]（回车或 yes 保留）： ' answer || die '输入中断，已取消'
    case ${answer,,} in ''|y|yes) break ;; esac
    if [[ $answer =~ ^[1-9][0-9]{2,8}$ ]]; then id=$answer; break; fi
    echo 'CTID 应为 100 到 999999999' >&2
  done
  while [[ -z $hostname ]]; do
    read -r -p "主机名 [maa-ezgui-${id:-<CTID>}]（回车或 yes 保留）： " answer || die '输入中断，已取消'
    case ${answer,,} in ''|y|yes) break ;; esac
    if valid_hostname "$answer"; then hostname=$answer; break; fi
    echo '请输入 1 至 63 位字母、数字或连字符，首尾不能用连字符' >&2
  done
fi
resource cores 'CPU 核心数' 4
resource memory '内存 MiB（6144 MiB = 6 GiB）' 6144
resource disk '磁盘 GiB' 40
if ((create)); then
  echo "新建 Debian 12 特权 CT ${id:-自动编号}，主机名 ${hostname:-maa-ezgui-${id:-<CTID>}}，$cores 核 / $memory MiB / $disk GiB，$bridge DHCP，开机自启"
  echo "模板存储 ${templates:-自动}，磁盘存储 ${storage:-自动}"
elif ((purge)); then echo "危险：先撤销适配，再永久销毁 CT $id 和磁盘。仅允许本安装器创建的 CT。"
elif ((undo)); then echo "撤销 CT $id 的适配，保留容器、游戏数据与备份"
else echo "适配已停止的 CT $id，保留原特权类型、存储、网络和自启策略"; fi
risk='共享内核风险：特权 LXC 会放开容器能力与 AppArmor 并与宿主机共享内核，容器被攻破可能危及宿主机。强隔离请用独立 VM 运行 bootstrap.sh。'
if ((!undo)); then
  echo "$risk"
  echo "启用 nesting，仅已有非特权 CT 启用 keyctl；特权 CT 放开 lxc.cap.drop 与 AppArmor 以运行 Redroid，不改宿主机 sysctl。独立 BinderFS（0666），GPU：${gpu:-软件渲染}。完成后启动 CT，放入面板安装脚本。"
fi
if ((dry && undo)); then
  echo "只读核对 CT $id 的身份、停机状态、配置、BinderFS 和 systemd 文件。"
  if [[ ! -d /var/lib/maa-ezgui-pve/$id || $EUID != 0 ]]; then
    echo '冲突：缺少可读的适配记录，保留全部资源。'
    exit 0
  fi
elif ((dry)); then echo '预演结束，未写入。正式执行时校验 PVE、存储、CT 状态及内核。'; exit 0; fi
((EUID == 0)) && [[ -d /etc/pve/lxc && -f /sys/fs/cgroup/cgroup.controllers ]] || die '需要在运行 cgroup v2 的 PVE 宿主机以 root 执行'
for tool in pct pvesh pvesm pveam python3 systemctl perl flock findmnt sha256sum; do command -v "$tool" >/dev/null || die "缺少 $tool"; done
[[ $(uname -m) == x86_64 ]] || die '当前宿主机入口仅支持 x86_64 PVE'
if [[ -z $id ]]; then id=$(pvesh get /cluster/nextid); fi
[[ $id =~ ^[1-9][0-9]{2,8}$ ]] || die '无法获取 CTID'
if ((!dry)); then
  exec 9>>"/run/maa-ezgui-setup-$id.lock"
  flock -n 9 || die '该 CT 正在配置'
fi
state=/var/lib/maa-ezgui-pve/$id
unit=maa-ezgui-binder-$id.service
drop=/etc/systemd/system/pve-container@$id.service.d
mount=/dev/maa-ezgui-binder-$id
conf=/etc/pve/lxc/$id.conf
runtime=/run/maa-ezgui-binder-$id.conf
for path in "${state%/*}" "$state" "$drop" "$mount"; do
  [[ ! -L $path ]] || die "冲突：拒绝符号链接 $path"
  if [[ -e $path ]]; then
    [[ -d $path && $(stat -c %u "$path") == 0 ]] && (( (8#$(stat -c %a "$path") & 022) == 0 )) || die "冲突：不安全目录 $path"
  fi
done
if ((undo)) && [[ ! -d $state ]]; then
  echo '冲突：无活动适配记录（可能已撤销），保留全部资源。'
  ((!purge)) || die '没有创建凭据，禁止销毁'
  exit 0
fi
choose_store() {
  local list
  list=$(pvesm status --content "$1" | awk '$3=="active"{print $1}')
  if [[ -n $2 ]]; then grep -Fxq "$2" <<<"$list" || die "存储 $2 不可用"; echo "$2"
  elif grep -Fxq "$3" <<<"$list"; then echo "$3"
  elif [[ -n $list ]]; then echo "${list%%$'\n'*}"
  else die "没有支持 $1 的存储"; fi
}
if [[ -e $state/destroyed || -L $state/destroyed ]]; then
  ((purge)) && [[ ! -e $conf && -f $state/destroyed && ! -L $state/destroyed ]] ||
    die '冲突：存在待清理的销毁记录，请核对 CTID 是否已复用'
elif ((create)); then
  [[ ! -e $conf && ! -e $state && -d /sys/class/net/$bridge/bridge ]] || die 'CTID 已占用、存在旧状态或网桥不可用'
  hostname=${hostname:-maa-ezgui-$id}
  if [[ -e /var/lib/lxc/$id || -L /var/lib/lxc/$id ]]; then
    die "已有 /var/lib/lxc/$id，保留原目录。请用 --create --ctid 指定其他空闲编号。"
  fi
  pvesh get /cluster/nextid --vmid "$id" >/dev/null || die "无法确认 CT $id 在集群内可用"
  storage=$(choose_store rootdir "$storage" local-lvm)
  templates=$(choose_store vztmpl "$templates" local)
  echo "CT $id，主机名 $hostname，磁盘 $storage，模板 $templates"
else
  [[ -f $conf && $(pct status "$id") == 'status: stopped' ]] || die '请确认目标 CT 位于本机且已停止，脚本不会强制关机'
fi
if [[ -n $gpu ]]; then [[ -c /dev/dri/$gpu ]] || die '指定的 GPU 不存在'; fi
if ((!undo)); then echo "$risk"; fi
if ((!yes && !dry)); then
  read -r -p "确认执行上述适配或撤销操作（CT $id）？[y/N] " answer || die '输入中断，已取消'
  [[ ${answer,,} == y || ${answer,,} == yes ]] || die '已取消'
fi

# Modify only the live configuration under the same lock as pct. Preserve
# snapshot sections, unrelated features and any other device mappings.
configure() {
  perl -MPVE::LXC -MPVE::LXC::Config -MPVE::Cluster -MJSON::PP - "$id" "$state" "$gpu" "$1" "${token:-}" "$purge" <<'PERL'
use strict;
use warnings;
use Digest::SHA qw(sha256_hex);
my ($id, $state, $gpu, $action, $token, $purge) = @ARGV;
my $json = JSON::PP->new->canonical->utf8;
my $class = 'PVE::LXC::Config';
my $include = "/run/maa-ezgui-binder-$id.conf";
my $file = "$state/change.json";
# Fingerprint only stable container identity and LXC/device entries so normal
# PVE UI edits (static IP, gateway, DNS, cores, memory, onboot, hostname) do
# not block rollback or purge.
sub fingerprint {
    my ($c, $edit) = @_;
    my %base;
    for my $k (qw(arch ostype rootfs unprivileged)) {
        $base{$k} = $c->{$k} if exists $c->{$k};
    }
    my @lxc = @{$c->{lxc} // []};
    if ($edit) {
        @lxc = grep { $_->[0] ne 'lxc.include' || $_->[1] ne $include } @lxc;
    }
    $base{lxc} = \@lxc if @lxc;
    return sha256_hex($json->encode(\%base));
}
PVE::Cluster::cfs_update();
$class->lock_config($id, sub {
    my $c = $class->load_config($id);
    $class->check_lock($c);
    die "CT running or pending changes\n" if PVE::LXC::check_running($id) || keys %{$c->{pending} // {}};
    die "Unsupported CT\n" if $c->{template} || ($c->{ostype} // '') !~ /^(debian|ubuntu)$/;
    my $uid = $c->{unprivileged} ? 100000 : 0;
    my @raw = @{$c->{lxc} // []};
    die "Custom ID mapping requires review\n" if grep { $_->[0] eq 'lxc.idmap' } @raw;
    my @own = grep { $_->[0] eq 'lxc.include' && $_->[1] eq $include } @raw;
    my $change;
    if (-e $file) {
        open my $fh, '<', $file or die $!;
        $change = decode_json(do {local $/; <$fh>});
        die "CT identity changed\n" if $change->{rootfs} ne $c->{rootfs} || $change->{uid} != $uid;
        die "GPU selection changed, roll back first\n" if $gpu && $gpu ne $change->{gpu};
    }
    if ($change && defined $change->{created_by}) {
        die "CT configuration or identity changed\n" unless $change->{ctid} eq $id
            && (!@own || $raw[-1]->[1] eq $include)
            && (($change->{fingerprint_version} // 1) < 2 || $change->{fingerprint} eq fingerprint($c, @own ? $change : undef));
    }
    if ($purge) {
        die "No matching installer creation proof\n" unless $change && !$uid
            && ($change->{created_by} // '') eq 'pve-setup'
            && ($change->{token} // '') =~ /^maa-ezgui-[0-9a-f-]{36}$/
            && ($c->{description} // '') =~ /^\Q$change->{token}\E\s*$/;
    }
    if (@own) {
        die "Managed configuration changed, inspect backup\n" unless $change && @own == 1
            && ($c->{features} // '') eq $change->{after}
            && (!$change->{key} || ($c->{$change->{key}} // '') eq $change->{value});
        if ($action eq 'undo') {
            $c->{lxc} = [grep { $_->[0] ne 'lxc.include' || $_->[1] ne $include } @raw];
            if (defined $change->{before}) { $c->{features} = $change->{before} }
            else { delete $c->{features} }
            delete $c->{$change->{key}} if $change->{key};
            $class->write_config($id, $c);
        }
    } elsif ($action eq 'undo' || $action eq 'verify') {
        die "Missing configuration backup\n" unless $change && ($c->{features} // '') eq ($change->{before} // '');
    } else {
        die "Custom ID map, include or Binder mapping requires review\n"
            if grep { $_->[0] =~ /^lxc\.(idmap|include)$/ || $_->[1] =~ /binder/ } @raw;
        die "Existing Binder device\n" if grep { /^dev\d+$/ && $c->{$_} =~ /binder/ } keys %$c;
        my @features = grep { !/^nesting=/ && (!$uid || !/^keyctl=/) } split /,/, ($c->{features} // '');
        push @features, 'nesting=1';
        push @features, 'keyctl=1' if $uid;
        my $edit = {rootfs=>$c->{rootfs}, uid=>$uid, before=>$c->{features}, after=>join(',',@features), gpu=>$gpu};
        if (!$change || defined $change->{created_by}) {
            die "Unexpected creation token\n" if $token && ($c->{description} // '') !~ /^\Q$token\E\s*$/;
            $edit->{created_by} = $change ? $change->{created_by} : ($token ? 'pve-setup' : 'existing');
            $edit->{token} = $change ? $change->{token} : ($token // '');
            $edit->{ctid} = "$id";
            $edit->{hostname} = $c->{hostname};
            $edit->{fingerprint_version} = 2;
            $edit->{fingerprint} = fingerprint($c, undef);
        }
        if ($gpu) {
            die "Existing GPU mapping\n" if grep { /^dev\d+$/ && $c->{$_} =~ m{/dev/dri/} } keys %$c;
            my ($key) = grep { $class->option_exists($_) && !exists $c->{$_} } map { "dev$_" } 0..255;
            die "No available PVE device slot\n" unless $key;
            $edit->{key} = $key;
            $edit->{value} = $c->{$key} = "/dev/dri/$gpu,mode=0660";
        }
        if ($action eq 'plan' || $action eq 'apply') {
            die "Previous transaction differs\n" if $change && $json->encode($change) ne $json->encode($edit);
            if (!$change) {
                open my $out, '>', "$file.new" or die $!;
                print $out $json->encode($edit);
                close $out or die $!;
                rename "$file.new", $file or die $!;
            }
        }
        if ($action eq 'apply') {
            $c->{features} = $edit->{after};
            push @raw, ['lxc.include', $include];
            $c->{lxc} = \@raw;
            $class->write_config($id, $c);
        }
    }
    print "$uid\n";
});
PERL
}

state_digest() (
  cd "$state"
  sha256sum original.conf change.json binder.py service drop-in
)

# Old transactions predate the checksum and creation proof. They can only
# undo the fields recorded in change.json, never dispose of a CT.
check_state() {
  local pair path file
  for file in original.conf change.json binder.py service drop-in; do
    path=$state/$file
    [[ -f $path && ! -L $path && $(stat -c %u "$path") == 0 ]] || die "冲突：记录不完整 $path"
  done
  if [[ -e $state/checksum || -L $state/checksum ]]; then
    [[ -f $state/checksum && ! -L $state/checksum ]] && state_digest | cmp -s - "$state/checksum" || die '冲突：适配记录已改变'
  elif ((purge)) || grep -q '"created_by"' "$state/change.json"; then
    die '冲突：缺少受信的创建或适配记录'
  fi
  for pair in "service:/etc/systemd/system/$unit" "drop-in:$drop/50-maa-ezgui.conf"; do
    path=${pair#*:}
    if [[ -e $path || -L $path ]]; then
      [[ -f $path && ! -L $path && $(stat -c %u:%g:%a "$path") == 0:0:644 ]] &&
        cmp -s "$state/${pair%%:*}" "$path" || die "冲突：服务配置已改变 $path"
    elif [[ -f $state/applied ]]; then
      die "冲突：服务配置已丢失 $path"
    fi
  done
}

# /run and device numbers are regenerated on every boot. Verify the current
# rules against the actual devices, without executing code from the backup.
check_mount() {
  python3 -I -B - "$mount" "$runtime" "$uid" <<'PYTHON'
import os, pathlib, stat, sys
root, runtime = map(pathlib.Path, sys.argv[1:3])
uid = int(sys.argv[3])
mounts = [line.split() for line in pathlib.Path("/proc/self/mountinfo").read_text().splitlines()]
matches = [m for m in mounts if m[4] == str(root) or m[4].startswith(str(root) + "/")]
if not matches and not os.path.lexists(runtime):
    if root.exists() and any(root.iterdir()):
        sys.exit(f"冲突：未挂载的目录含未知文件 {root}")
    sys.exit(0)
if len(matches) != 1 or matches[0][4] != str(root) or matches[0][matches[0].index("-")+1] != "binder":
    sys.exit("冲突：BinderFS 挂载与记录不符")
if os.path.lexists(runtime):
    info = runtime.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_uid or stat.S_IMODE(info.st_mode) != 0o600:
        sys.exit("冲突：Binder 规则文件不安全")
    base = ""
    for name in ("binder", "hwbinder", "vndbinder"):
        node = root / name
        info = node.lstat()
        if (not stat.S_ISCHR(info.st_mode) or stat.S_IMODE(info.st_mode) not in (0o600, 0o666)
                or info.st_uid != uid or info.st_gid != uid):
            sys.exit(f"冲突：设备权限已变化 {node}")
        dev = info.st_rdev
        base += f"lxc.cgroup2.devices.allow = c {os.major(dev)}:{os.minor(dev)} rwm\n"
        base += f"lxc.mount.entry = {node} dev/{name} none bind,create=file 0 0\n"
    allowed = {base}
    if uid == 0:
        allowed.add("lxc.cap.drop =\nlxc.apparmor.profile = unconfined\n" + base)
    if runtime.read_text() not in allowed:
        sys.exit("冲突：Binder 规则已变化")
print("mounted")
PYTHON
}

cleanup_deleted_ct() {
  [[ ! -e $conf && ! -L $conf ]] && pvesh get /cluster/nextid --vmid "$id" >/dev/null ||
    die '无法确认集群中 CT 编号已释放，保留剩余文件'
  python3 -I -B - "/var/lib/lxc/$id" "$1" <<'PYTHON'
import os, pathlib, stat, sys
root = pathlib.Path(sys.argv[1])
if not os.path.lexists(root):
    sys.exit(0)
info = root.lstat()
if (not stat.S_ISDIR(info.st_mode) or info.st_uid or info.st_mode & 0o022
        or f"{info.st_dev}:{info.st_ino}" != sys.argv[2]):
    sys.exit(f"冲突：目录身份改变，保留 {root}")
for line in pathlib.Path("/proc/self/mountinfo").read_text().splitlines():
    target = line.split()[4]
    if target == str(root) or target.startswith(str(root) + "/"):
        sys.exit(f"冲突：仍有活动挂载，保留 {root}")
for path in root.iterdir():
    mode = path.lstat().st_mode
    if path.name == "rules.seccomp" and stat.S_ISREG(mode):
        path.unlink()
    elif path.name == "passthrough" and stat.S_ISDIR(mode) and not any(path.iterdir()):
        path.rmdir()
    else:
        print(f"保留未知或非空项目 {path!r}", file=sys.stderr)
if not any(root.iterdir()):
    root.rmdir()
PYTHON
}

if [[ -d $state ]]; then check_state; fi
if [[ -f $state/destroyed ]]; then
  # A previous pct destroy succeeded but a mount or cluster check blocked cleanup.
  read -r deleted_id dir_identity checksum <"$state/destroyed"
  [[ $deleted_id == "$id" && $dir_identity =~ ^[0-9]+:[0-9]+$ && $checksum == "$(sha256sum < "$state/checksum")" ]] &&
    grep -q '"created_by":"pve-setup"' "$state/change.json" || die '冲突：无法核对销毁记录'
  if ((dry)); then echo 'CT 已销毁，仅重试已知残留清理。'; exit 0; fi
  cleanup_deleted_ct "$dir_identity"
  mv -T "$state" "$state.backup-$(date +%s%N)"
  exit 0
fi
if ((undo)); then
  uid=$(configure verify) || die '冲突：CT 身份、创建凭据或配置不匹配，保留资源'
  if ((dry)); then
    check_mount >/dev/null || die '冲突：保留 BinderFS 及全部适配'
    echo '预演结束，记录匹配，未写入。'
    exit 0
  fi
  if ((purge)); then
    echo "危险：永久删除 CT $id 的全部磁盘、游戏和面板数据，无法撤销！"
    read -r -p "再次输入数字 $id 确认永久销毁：" answer || die '输入中断，已取消'
    [[ $answer == "$id" ]] || die '编号不符，已取消'
  fi
  check_state
  mounted=$(check_mount) || die '冲突：挂载已变化'
  configure undo >/dev/null
  rm -f -- "$state/applied"
  rm -f -- "$drop/50-maa-ezgui.conf" "/etc/systemd/system/$unit"
  systemctl daemon-reload
  rm -f -- "$runtime"
  if [[ $mounted == mounted ]]; then umount "$mount"; fi
  if [[ -d $mount ]]; then rmdir -- "$mount" || die '挂载目录非空，保留现场'; fi
  if ((purge)); then
    dir_identity=$(stat -c %d:%i "/var/lib/lxc/$id" 2>/dev/null || true)
    configure verify >/dev/null
    pct destroy "$id"
    printf '%s %s %s\n' "$id" "${dir_identity:-0:0}" "$(sha256sum < "$state/checksum")" >"$state/destroyed.new"
    mv -T "$state/destroyed.new" "$state/destroyed"
    cleanup_deleted_ct "$dir_identity"
    echo "已销毁 CT $id。"
  else
    echo '已撤销透传。CT 保持关机，未删除任何容器。'
  fi
  mv -T "$state" "$state.backup-$(date +%s%N)"
  exit 0
fi

# Both entry points can be downloaded alone. Keep their download helpers identical.
download() {
  local url=$1 dest=$2 remaining=14400 retries=2 restarted=0
  local deadline=$((SECONDS + remaining)) status rc meter=()
  [[ -t 2 ]] || meter=(--silent --show-error)
  while ((remaining > 0)); do
    rc=0
    status=$(curl -q --fail --location --proto '=https' --proto-redir '=https' \
      --connect-timeout 20 --max-time "$remaining" --speed-limit 1024 --speed-time 600 \
      -C - "${meter[@]}" --write-out '%{http_code}' --output "$dest" "$url") || rc=$?
    if [[ $status == 416 || $rc == 33 ]]; then
      rm -f -- "$dest" || return 1
      ((restarted == 0)) || break
      restarted=1
      echo "${dest##*/} 无法续传，重新下载。" >&2
    elif ((rc == 0)); then
      return 0
    else
      ((retries > 0 && rc < 128 && SECONDS + 1 < deadline)) || break
      retries=$((retries - 1))
      echo "${dest##*/} 下载中断，正在重试续传。" >&2
      sleep 1
    fi
    remaining=$((deadline - SECONDS))
  done
  echo "${dest##*/} 下载失败或已超时，请检查网络后重试。" >&2
  return 1
}
verify() {
  if [[ $1 =~ ^[a-fA-F0-9]{64}$ ]] && printf '%s  %s\n' "$1" "$2" | sha256sum --check --status -; then
    return 0
  fi
  rm -f -- "$2"
  return 1
}

if ((local_files)); then
  binary=$src/../maa-ezgui
  if [[ ! -x $binary ]]; then binary=$src/../dist/maa-ezgui; fi
  [[ -f $binary && -x $binary ]] || die '本地模式需要完整的 amd64 解压包或已构建的源码目录'
  python3 -I -B - "$binary" <<'ELF'
import sys
with open(sys.argv[1], "rb") as f:
    header = f.read(20)
if header[:6] != b"\x7fELF\x02\x01" or header[18:20] != b"\x3e\x00":
    sys.exit("本地包不是 Linux amd64 二进制，请核对架构。")
ELF
  files=(install.sh bootstrap-rollback.sh doctor.sh binder.py docker-compose.yml Dockerfile.ws-scrcpy .env.example maa-ezgui-docker-helper.sh maa-ezgui-panel-update-helper.sh sudoers.d-maa-ezgui maa-ezgui.service)
  for file in "${files[@]}"; do [[ -s $src/$file ]] || die "本地缺少 $file"; done
else
  command -v curl >/dev/null || die '缺少 curl，可改用完整解压包的 --local 模式'
  src=$(mktemp -d)
  trap 'rm -rf -- "$src"' EXIT
  base=https://github.com/$repo/releases/download/$release
  if [[ $release == latest ]]; then base=https://github.com/$repo/releases/latest/download; fi
  download "$base/SHA256SUMS" "$src/SHA256SUMS"
  for file in binder.py bootstrap.sh; do
    download "$base/$file" "$src/$file"
    digest=$(awk -v f="$file" 'NF==2 && $2==f {print $1}' "$src/SHA256SUMS")
    verify "$digest" "$src/$file" || die "$file SHA-256 缺失、重复或不匹配。"
  done
fi
[[ -s $src/binder.py && -s $src/bootstrap.sh ]] || die '缺少配套脚本'
if ((!create)); then uid=$(configure check); fi
if [[ ! -d $state ]]; then
  for path in "/etc/systemd/system/$unit" "$drop/50-maa-ezgui.conf" "$runtime" "$mount"; do
    [[ ! -e $path && ! -L $path ]] || die "冲突：已存在 $path"
  done
fi
if ! grep -qw binder /proc/filesystems; then modprobe binder_linux || die 'PVE 内核缺少 binder_linux'; fi
grep -qw binder /proc/filesystems || die '当前内核没有 binderfs 支持'
if ((create)); then
  token="maa-ezgui-$(cat /proc/sys/kernel/random/uuid)"
  pveam update
  template=$(pveam available --section system | awk '$2 ~ /^debian-12-standard_[-+.0-9]+_amd64[.]tar[.](zst|xz|gz)$/ {print $2}' | sort -V | tail -1)
  [[ -n $template ]] || die 'PVE 未提供 Debian 12 amd64 模板'
  volume="$templates:vztmpl/$template"
  if ! pveam list "$templates" | awk -v v="$volume" '$1==v{found=1} END{exit !found}'; then
    pveam download "$templates" "$template"
  fi
  # Allow the mapped tar process to traverse directories created by pct.
  (
    umask 022
    pct create "$id" "$volume" --hostname "$hostname" --unprivileged 0 --description "$token" --onboot 1 \
      --cores "$cores" --memory "$memory" --rootfs "$storage:$disk" --net0 "name=eth0,bridge=$bridge,ip=dhcp"
  )
  echo "已创建 CT $id。若后续失败，请保留容器并用 --ctid $id 重试。"
  uid=$(configure check)
fi
[[ $uid == 0 || $uid == 100000 ]] || die '无法确定容器 UID 映射'
# Publish the complete record before making any adaptations. Interrupted
# staging never masks a valid installation or claims another CT's resources.
if [[ ! -d $state ]]; then
  mkdir -p "${state%/*}"
  final_state=$state
  state=$(mktemp -d "$state.prepare.XXXXXXXX")
  install -m 0600 "$conf" "$state/original.conf"
  configure plan >/dev/null
  install -m 0600 "$src/binder.py" "$state/binder.py"
  cat >"$state/service" <<UNIT
[Unit]
Description=Prepare private Android Binder devices for CT $id
Before=pve-container@$id.service
[Service]
Type=oneshot
ExecStart=/usr/bin/python3 -I -B $final_state/binder.py --ctid $id --uid $uid
UNIT
  cat >"$state/drop-in" <<UNIT
[Unit]
Requires=$unit
After=$unit
UNIT
  state_digest >"$state/checksum"
  mv -T "$state" "$final_state"
  state=$final_state
else
  configure plan >/dev/null
  check_mount >/dev/null
  cmp -s "$src/binder.py" "$state/binder.py" || die 'Binder 脚本版本不同，请先撤销适配'
fi
python3 -I -B "$state/binder.py" --ctid "$id" --uid "$uid"
mkdir -p "$drop"
install -m 0644 "$state/service" "/etc/systemd/system/$unit"
install -m 0644 "$state/drop-in" "$drop/50-maa-ezgui.conf"
systemctl daemon-reload
configure apply >/dev/null
touch "$state/applied"
pct start "$id" || die "CT 启动失败，检查 pve-container@$id 和 $unit 日志，或在关机后 --rollback --ctid $id"
for _ in {1..45}; do
  if pct exec "$id" -- test -d /run/systemd/system 2>/dev/null; then break; fi
  sleep 1
done
pct exec "$id" -- bash -ec 'for n in binder hwbinder vndbinder; do test -c "/dev/$n"; (exec 3<>"/dev/$n"); done' ||
  die '容器无法打开 Binder，检查设备权限、UID 映射与 cgroup。未自动放宽权限。'
# Use a fresh private directory. A local bundle must keep its own binary
# even when a newer (or older) release exists on GitHub.
dir=$(pct exec "$id" -- mktemp -d /root/maa-ezgui.XXXXXXXX)
[[ $dir =~ ^/root/maa-ezgui\.[a-zA-Z0-9]{8}$ ]] || die '无法创建 CT 内安装目录'
target=$dir/bootstrap.sh
if ((local_files)); then
  pct exec "$id" -- mkdir "$dir/deploy"
  pct push "$id" "$binary" "$dir/maa-ezgui" --perms 0700
  for file in "${files[@]}"; do
    pct push "$id" "$src/$file" "$dir/deploy/$file" --perms 0600
  done
  target=$dir/deploy/bootstrap.sh
fi
pct push "$id" "$src/bootstrap.sh" "$target" --perms 0700
echo "CT $id 已启动，原配置备份在 $state/original.conf。请在 PVE 控制台运行第二个脚本："
echo "pct exec $id -- bash $target --repo $repo --release $release"
