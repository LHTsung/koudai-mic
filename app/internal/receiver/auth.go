package receiver

import (
	"regexp"
	"strings"

	"github.com/pion/stun/v4"
)

// ICE 規定的 ice-char；嚴格限制才能安全放進合成的 SDP。
var remoteUfrag = regexp.MustCompile(`^[A-Za-z0-9+/]{4,256}$`)

// Authenticate 驗證 STUN Binding Request 的 MESSAGE-INTEGRITY，成功才回傳手機的 ufrag。
// 失敗時不配置任何連線狀態，也不回應。
func Authenticate(data []byte, ufrag, pwd string) (string, bool) {
	if len(data) > 1500 || !stun.IsMessage(data) {
		return "", false
	}
	m := &stun.Message{Raw: append([]byte(nil), data...)}
	if m.Decode() != nil || m.Type != stun.BindingRequest {
		return "", false
	}
	var user stun.Username
	if user.GetFrom(m) != nil {
		return "", false
	}
	local, remote, ok := strings.Cut(string(user), ":")
	if !ok || local != ufrag || !remoteUfrag.MatchString(remote) {
		return "", false
	}
	if stun.NewShortTermIntegrity(pwd).Check(m) != nil {
		return "", false
	}
	return remote, true
}
