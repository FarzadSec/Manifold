package browserproxy

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

const deviceTagLength = 16

// DeviceLogin is what a signed-in device gives the proxy: a name that tells the account's devices
// apart for its user limit, and a secret good for that device alone, not the account's password.
func DeviceLogin(account, password, device string) (name, secret string) {
	sum := sha256.Sum256([]byte("browser-device|" + device))
	tag := hex.EncodeToString(sum[:])[:deviceTagLength]
	return base64.RawURLEncoding.EncodeToString([]byte(account)) + "." + tag, deviceSecret(password, tag)
}

func deviceSecret(password, tag string) string {
	mac := hmac.New(sha256.New, []byte(password))
	mac.Write([]byte("browser-proxy|" + tag))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// login is a name and secret taken apart: device is empty when the account's own were given.
type login struct{ account, device, secret string }

func parseLogin(name, secret string) (login, bool) {
	encoded, tag, ok := strings.Cut(name, ".")
	if ok && len(tag) == deviceTagLength && strings.Trim(tag, "0123456789abcdef") == "" {
		if account, err := base64.RawURLEncoding.DecodeString(encoded); err == nil {
			return login{account: string(account), device: tag, secret: secret}, true
		}
	}
	return login{account: name, secret: secret}, false
}

// opens reports whether the login's secret is right for an account with this password.
func (l login) opens(password string) bool {
	want := password
	if l.device != "" {
		want = deviceSecret(password, l.device)
	}
	return password != "" && subtle.ConstantTimeCompare([]byte(want), []byte(l.secret)) == 1
}
