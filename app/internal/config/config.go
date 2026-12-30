// Package config 保存連線憑證與設定。Config 與連線網址都不可寫進 log。
package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// 防火牆規則只開放這段 port。
const (
	MinPort = 47810
	MaxPort = 47830
)

// Roles 依序是 Windows 的 eConsole、eMultimedia、eCommunications 三個角色的裝置 ID。
type Roles [3]string

type Defaults struct {
	Playback  Roles `json:"playback"`
	Recording Roles `json:"recording"`
}

// PendingRestore 是安裝 VB-CABLE 前的預設裝置，等虛擬裝置出現後才能還原。
type PendingRestore struct {
	Defaults
	BootID string `json:"bootId"` // 安裝當時的開機編號，用來判斷重新開機了沒
}

type Config struct {
	Ufrag          string          `json:"ufrag"`
	Pwd            string          `json:"pwd"`
	Certificate    string          `json:"certificate"`
	PrivateKey     string          `json:"privateKey"`
	UDPPort        int             `json:"udpPort"`
	AutoDefault    bool            `json:"autoDefault"`
	PrevMic        Roles           `json:"prevMic"`
	FirewallExe    string          `json:"firewallExe"`
	PendingRestore *PendingRestore `json:"pendingRestore,omitempty"`
}

var (
	validUfrag = regexp.MustCompile(`^[A-Za-z0-9]{8}$`)
	validPwd   = regexp.MustCompile(`^[A-Za-z0-9]{32}$`)
)

func token(n int) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]byte, 0, n)
	b := make([]byte, n*2)
	for {
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		for _, v := range b {
			if v >= 248 { // 248 是 62 的倍數，超過的丟掉才會均勻
				continue
			}
			if out = append(out, alphabet[v%62]); len(out) == n {
				return string(out), nil
			}
		}
	}
}

// Rotate 重新產生帳密與憑證，舊的 QR code 隨即失效。
func (c *Config) Rotate() error {
	ufrag, err := token(8)
	if err != nil {
		return err
	}
	pwd, err := token(32)
	if err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "KoudaiMic"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	c.Ufrag, c.Pwd = ufrag, pwd
	c.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	c.PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv}))
	return nil
}

func (c *Config) Validate() error {
	if !validUfrag.MatchString(c.Ufrag) || !validPwd.MatchString(c.Pwd) || c.UDPPort < MinPort || c.UDPPort > MaxPort {
		return errors.New("設定內容不正確")
	}
	b, _ := pem.Decode([]byte(c.Certificate))
	if b == nil {
		return errors.New("缺少憑證")
	}
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return err
	}
	if time.Now().After(cert.NotAfter) {
		return errors.New("憑證已過期")
	}
	if b, _ = pem.Decode([]byte(c.PrivateKey)); b == nil {
		return errors.New("缺少私鑰")
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return err
	}
	if ec, ok := k.(*ecdsa.PrivateKey); !ok || !ec.PublicKey.Equal(cert.PublicKey) {
		return errors.New("憑證與私鑰不符")
	}
	return nil
}

func fresh() (*Config, error) {
	c := &Config{UDPPort: MinPort, AutoDefault: true}
	return c, c.Rotate()
}

// Load 讀取設定；第一次使用會建立新的。
// 檔案損毀或憑證過期時重建連線資料，但盡量保留其他欄位（例如待還原的麥克風）。
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	c, ferr := fresh()
	if ferr != nil {
		return nil, ferr
	}
	if err == nil {
		old := &Config{UDPPort: MinPort, AutoDefault: true}
		if json.Unmarshal(b, old) == nil {
			if old.Validate() == nil {
				return old, nil
			}
			c.AutoDefault, c.PrevMic = old.AutoDefault, old.PrevMic
			c.FirewallExe, c.PendingRestore = old.FirewallExe, old.PendingRestore
		}
	}
	return c, Save(path, c)
}

// Save 先寫暫存檔再取代，寫到一半斷電也不會留下壞檔。
func Save(path string, c *Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return replace(f.Name(), path)
}
