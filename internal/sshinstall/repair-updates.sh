# Fixed operation for an enrolled Linux systemd Node. No downloaded code.
set +x
set -eu
umask 077
PATH=/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
unset CDPATH ENV BASH_ENV DBUS_SYSTEM_BUS_ADDRESS SYSTEMD_BUS_ADDRESS SYSTEMD_HOST SYSTEMD_MACHINE SYSTEMD_OFFLINE SYSTEMD_UNIT_PATH
unit=hopaxis-node.service
state=/var/lib/hopaxis/node
private=/var/lib/private/hopaxis/node
program=/usr/local/bin/hopaxis
drop=/etc/systemd/system/$unit.d
file=$drop/90-hopaxis-node-exec.conf
refuse(){ echo "$1" >&2; exit 1; }
root_owned(){
    [ ! -L "$1" ] && [ "$(stat -c %u "$1")" = 0 ] && [ -z "$(find "$1" -maxdepth 0 -perm /022 -print)" ]
}
online(){
    "$program" node-status --data "$state" --id '@NODE@' --fingerprint '@PIN@' --version '@VERSION@' --since "$1" </dev/null 2>/dev/null | grep -qx online
}
flags(){
    pid=$(systemctl --system show "$unit" -p MainPID --value)
    case "$pid" in ''|0|*[!0-9]*) return 1;; esac
    awk -v path="$private" '$5==path { v=$6 } END {if (!v) exit 1;print v}' "/proc/$pid/mountinfo"
}
[ "$(id -u)" = 0 ] && [ -d /run/systemd/system ] || refuse '请在原生 systemd 节点用 root 执行。'
[ "$(readlink -f "$state")" = "$private" ] && [ "$(stat -Lc %a "$private")" = 700 ] || refuse '节点数据目录不符合标准安装布局。'
for folder in /etc/systemd /etc/systemd/system /usr/local /usr/local/bin; do root_owned "$folder" || refuse '系统目录权限异常。'; done
root_owned "$program" && [ -f "$program" ] && [ -x "$program" ] || refuse '节点监管程序权限异常。'
systemctl --system is-active --quiet "$unit" && online 0 || refuse '版本、身份或认证心跳不匹配，请在节点维护重新检查。'
before=$(flags) || refuse '无法核对服务内的真实挂载。'
case ",$before," in *,noexec,*) ;; *) echo '无需修复，目录已允许执行';exit 0;; esac
[ ! -e "$drop" ] || root_owned "$drop" || refuse '服务配置目录不安全。'
[ ! -L "$drop" ] && [ ! -e "$file" ] && [ ! -L "$file" ] || refuse '已有同名配置，请先人工核查。'
if [ ! -d "$drop" ]; then mkdir -m 0755 "$drop"; fi
root_owned "$drop" && [ -d "$drop" ] || refuse '无法安全创建配置目录。'
# Publish a complete drop-in without following or replacing existing files.
tmp=$(mktemp "$drop/.repair-XXXXXXXX")
installed=0
cleanup(){
    if [ "$installed" = 1 ] && [ "$tmp" -ef "$file" ]; then
        rm -f "$file"
        systemctl --system daemon-reload && systemctl --system restart "$unit" || echo '请立即核对原服务状态。' >&2
    fi
    rm -f "$tmp"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
printf '[Service]\nExecPaths=%s\n' "$private" >"$tmp"
chmod 0644 "$tmp"
ln -T "$tmp" "$file"
installed=1
since=$(date +%s)
systemctl --system daemon-reload
systemctl --system restart "$unit"
for i in $(seq 1 35); do
    if after=$(flags); then
        case ",$after," in *,noexec,*) refuse '执行限制仍生效，正在撤回本次配置。';; esac
        if online "$since"; then
            installed=0
            echo '修复完成，认证心跳正常'
            exit 0
        fi
    fi
    sleep 1
done
refuse '未确认原节点恢复，正在撤回本次配置。'
