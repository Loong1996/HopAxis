package managementrelay

import (
	"errors"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/ssh"
)

// Authorization is assembled from a locally derived account name, a
// validated loopback endpoint and a canonical Ed25519 public key. No text
// from the SSH login, display name, URL or browser becomes shell syntax.
type Authorization struct {
	AuthorizedKey string `json:"authorized_key"`
	Prepare       string `json:"prepare"`
	Remove        string `json:"remove"`
}

func ValidPublicKey(key string) bool {
	if len(key) > 128 || !strings.HasPrefix(key, "ssh-ed25519 ") {
		return false
	}
	pub, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(key))
	return err == nil && len(opts) == 0 && comment == "" && len(rest) == 0 && pub.Type() == ssh.KeyAlgoED25519 && strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) == key
}

func Authorize(r spec.ManagementRelayRoute, publicKey string) (Authorization, error) {
	if r.Validate() != nil || r.Mode != "reverse_ssh" || !ValidPublicKey(publicKey) {
		return Authorization{}, errors.New("反向中继需要经过核验的专用公钥和回环端口")
	}
	key := `restrict,port-forwarding,permitlisten="` + r.Listen + `",command="/bin/false" ` + publicKey
	replace := strings.NewReplacer("@ACCOUNT@", r.SSHUser(), "@LISTEN@", r.Listen, "@KEY@", key)
	return Authorization{AuthorizedKey: key,
		Prepare: "# HopAxis restricted relay enrollment v1\n" + replace.Replace("(\n"+commonScript+prepareScript+")\n"),
		Remove:  "# HopAxis restricted relay removal v1\n" + replace.Replace("(\n"+commonScript+removeScript+")\n")}, nil
}

const commonScript = `set +x +v
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
umask 077
die() { printf '%s\n' "$1" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die 'Root authorization required'
[ -d /etc/ssh/sshd_config.d ] && [ ! -L /etc/ssh/sshd_config.d ] || die 'OpenSSH drop-in directory required'
for cmd in sshd systemctl useradd userdel getent install cmp flock; do
    command -v "$cmd" >/dev/null || die "Missing $cmd"
done
account='@ACCOUNT@'
home="/var/lib/hopaxis-management-$account"
policy="/etc/ssh/sshd_config.d/20-hopaxis-$account.conf"
if systemctl is-active --quiet ssh.service; then service=ssh.service
elif systemctl is-active --quiet sshd.service; then service=sshd.service
else die 'Active OpenSSH systemd service required'; fi
exec 9>/run/hopaxis-relay-setup.lock
flock -w 10 9 || die 'Another authorization is in progress'
sshd -t || die 'Existing sshd configuration is invalid'
tmp=$(mktemp -d /run/hopaxis-relay.XXXXXXXX)
cleanup() { rm -f -- "$tmp/key" "$tmp/policy" "$tmp/effective"; rmdir -- "$tmp"; }
trap cleanup EXIT
cat >"$tmp/key" <<'HOPAXIS_KEY'
@KEY@
HOPAXIS_KEY
cat >"$tmp/policy" <<'HOPAXIS_POLICY'
# HopAxis managed reverse relay. Do not reuse this account.
Match User @ACCOUNT@
    AuthenticationMethods publickey
    PubkeyAuthentication yes
    AuthorizedKeysFile /var/lib/hopaxis-management-@ACCOUNT@/authorized_keys
    PasswordAuthentication no
    KbdInteractiveAuthentication no
    AllowTcpForwarding remote
    AllowStreamLocalForwarding no
    AllowAgentForwarding no
    X11Forwarding no
    GatewayPorts no
    PermitOpen none
    PermitListen @LISTEN@
    PermitTTY no
    PermitTunnel no
    PermitUserRC no
    MaxSessions 0
    ForceCommand /bin/false
Match all
HOPAXIS_POLICY
owned() {
    [ -d "$home" ] && [ ! -L "$home" ] && [ "$(stat -c '%u:%a' "$home")" = 0:755 ] &&
    [ -f "$policy" ] && [ ! -L "$policy" ] &&
    [ -f "$home/authorized_keys" ] && [ ! -L "$home/authorized_keys" ] &&
    cmp -s "$tmp/key" "$home/authorized_keys" && cmp -s "$tmp/policy" "$policy" &&
    getent passwd "$account" | awk -F: -v name="$account" -v dir="$home" '$1==name && $3>0 && $6==dir && $7=="/usr/sbin/nologin"{ok=1} END{exit !ok}'
}
`

const prepareScript = `[ -x /usr/sbin/nologin ] || die 'A non-login shell is required'
effective() {
    sshd -t && sshd -T -C "user=$account,host=localhost,addr=127.0.0.1" >"$tmp/effective" || return 1
    for line in 'authenticationmethods publickey' 'allowtcpforwarding remote' 'allowstreamlocalforwarding no' \
        'gatewayports no' 'permitopen none' 'permitlisten @LISTEN@' 'maxsessions 0' 'allowagentforwarding no' \
        'permittty no' 'permittunnel no' 'x11forwarding no' 'forcecommand /bin/false' "authorizedkeysfile $home/authorized_keys"; do
        grep -Fqx "$line" "$tmp/effective" || return 1
    done
}
if owned; then
    effective || die 'Existing SSH restrictions no longer match'
    exit 0
fi
for p in "$home" "$policy"; do
    [ ! -e "$p" ] && [ ! -L "$p" ] || die 'Refusing to replace existing files'
done
if getent passwd "$account" >/dev/null; then die 'Refusing to reuse an existing account'; fi
created=0
rollback() {
    rm -f -- "$home/authorized_keys" "$policy"
    if [ "$created" = 1 ]; then userdel "$account" || :; fi
    rmdir -- "$home" 2>/dev/null || :
    cleanup
}
trap rollback EXIT
install -d -m 0755 -o 0 -g 0 "$home"
useradd --system --no-create-home --no-user-group --shell /usr/sbin/nologin --home-dir "$home" "$account"
created=1
install -m 0644 -o 0 -g 0 "$tmp/policy" "$policy"
effective || die 'OpenSSH did not apply the required remote-only restrictions'
systemctl reload "$service" || die 'OpenSSH reload failed'
install -m 0644 -o 0 -g 0 "$tmp/key" "$home/authorized_keys"
trap cleanup EXIT
`

const removeScript = `owned || die 'Refusing to remove foreign or modified SSH configuration'
rm -- "$home/authorized_keys"
if ! userdel "$account"; then
    install -m 0644 -o 0 -g 0 "$tmp/key" "$home/authorized_keys"
    die 'Stop the dedicated relay before removing its account'
fi
rm -- "$policy"
sshd -t && systemctl reload "$service" || die 'Check OpenSSH configuration'
rmdir -- "$home" || die 'Extra files found in account directory'
`
