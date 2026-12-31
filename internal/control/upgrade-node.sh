bash <<'HOPAXIS_UPGRADE'
set +x
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin:/usr/local/bin
unset DOCKER_HOST DOCKER_CONTEXT DOCKER_TLS_VERIFY DOCKER_CERT_PATH
node='@NODE@'
pin='@PIN@'
old='@FROM@'
target='@TO@'
api='@PANEL@/api/v2/node/maintenance-trigger'
check() {
    local version=$1 id
    if [[ -x /usr/local/bin/hopaxis && -d /var/lib/hopaxis/node ]] &&
       /usr/local/bin/hopaxis node-status --data /var/lib/hopaxis/node --id "$node" --fingerprint "$pin" --version "$version" </dev/null 2>/dev/null | grep -qx online; then
        return 0
    fi
    command -v docker >/dev/null || return 1
    while read -r id; do
        [[ $id =~ ^[a-f0-9]{64}$ ]] || continue
        if docker exec "$id" /usr/local/bin/hopaxis node-status --data /data --id "$node" --fingerprint "$pin" --version "$version" </dev/null 2>/dev/null | grep -qx online; then return 0; fi
    done < <(docker ps -q --no-trunc --filter 'name=^/hopaxis-node$'; docker ps -q --no-trunc --filter 'label=com.docker.compose.service=node' --filter 'label=com.docker.compose.oneoff=False')
    return 1
}
if check "$target"; then echo "节点已在线 $target"; exit 0; fi
check "$old" || { echo '未在本机找到匹配身份和版本的在线节点，未执行升级。' >&2; exit 1; }
submit() {
    curl -qfsS --proto '=https' --connect-timeout 8 --max-time 18 --output /dev/null --write-out '%{http_code}' "$@" \
        -H 'Content-Type: application/json' --data-binary @- "$api" <<'HOPAXIS_TICKET'
{"ticket":"@TOKEN@"}
HOPAXIS_TICKET
}
if code=$(submit 2>/dev/null); then
    :
else
    rc=$?
    # Use the pinned management certificate for a self-signed panel. A
    # reverse proxy with another key must pass normal system PKI checks.
    [[ $rc == 60 && $code == 000 ]] || { echo '指令已失效或维护条件已变化，请核对面板任务。' >&2; exit 1; }
    code=$(submit --insecure --pinnedpubkey 'sha256//@CURLPIN@')
fi
[[ $code == 204 ]] || { echo '未收到维护确认，请核对管理地址。' >&2; exit 1; }
echo "已提交 $old → $target，下载和校验期间保留原有转发。切换会短暂中断连接。"
for ((i=0;i<180;i++)); do
    sleep 5
    if check "$target"; then echo "节点 $target 已通过认证心跳，升级完成。"; exit 0; fi
done
echo '尚未确认目标版本，请在节点维护查看下载来源、进度和回执。' >&2
exit 1
HOPAXIS_UPGRADE
