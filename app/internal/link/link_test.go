package link

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"koudaimic/internal/config"
)

func TestURLMatchesPhonePage(t *testing.T) {
	c, err := config.Load(filepath.Join(t.TempDir(), "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	u := URL("https://example.com/m/#old", c, []net.IP{net.ParseIP("192.168.1.100"), net.ParseIP("172.20.10.2")}, "書房的電腦")
	page, hash, _ := strings.Cut(u, "#")
	if page != "https://example.com/m/" {
		t.Fatal(page)
	}
	// 以下規則和 docs/app.js 的 parseLink 相同。
	p := strings.Split(hash, ".")
	if len(p) != 7 || p[0] != "1" || p[4] != "47810" || p[5] != "c0a80164-ac140a02" {
		t.Fatalf("欄位不對：%d 段", len(p))
	}
	if !regexp.MustCompile(`^[A-Za-z0-9]{4,32}$`).MatchString(p[1]) || !regexp.MustCompile(`^[A-Za-z0-9]{22,64}$`).MatchString(p[2]) {
		t.Fatal("ufrag 或 pwd 格式不對")
	}
	b, _ := pem.Decode([]byte(c.Certificate))
	want := sha256.Sum256(b.Bytes)
	if got, err := base64.RawURLEncoding.DecodeString(p[3]); err != nil || !slices.Equal(got, want[:]) {
		t.Fatal("憑證指紋不對")
	}
	if name, _ := base64.RawURLEncoding.DecodeString(p[6]); string(name) != "書房的電腦" {
		t.Fatal("電腦名稱不對")
	}
	if qr, err := QR(u); err != nil || !strings.HasPrefix(qr, "data:image/png;base64,") {
		t.Fatal(err)
	}
}

func TestSort(t *testing.T) {
	a := func(ip string, gw bool, i int) Address { return Address{net.ParseIP(ip), gw, i} }
	got := Sort([]Address{
		a("10.0.0.5", false, 1), a("169.254.3.4", true, 2), a("100.64.0.1", true, 3), a("8.8.8.8", true, 4),
		a("192.168.1.100", true, 9), a("172.20.10.2", false, 5), a("192.168.1.100", false, 6),
		a("172.32.0.1", true, 7), a("172.16.0.1", false, 8), a("10.0.0.6", false, 10),
	})
	var s []string
	for _, ip := range got {
		s = append(s, ip.String())
	}
	if want := "192.168.1.100 10.0.0.5 172.20.10.2 172.16.0.1"; strings.Join(s, " ") != want {
		t.Fatalf("得到 %v", s)
	}
}

func TestExcluded(t *testing.T) {
	for name, want := range map[string]bool{
		"Wi-Fi": false, "乙太網路": false, "Apple Mobile Device Ethernet": false, "vEthernet (WSL)": true,
		"VMware Network Adapter VMnet8": true, "VirtualBox Host-Only": true, "Tailscale": true, "ZeroTier One [abc]": true,
	} {
		if Excluded(name) != want {
			t.Errorf("%s 應為 %v", name, want)
		}
	}
}

func TestInterfacesOnThisMachine(t *testing.T) {
	ips, err := Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, ip := range ips {
		if !Private(ip) {
			t.Errorf("不該出現 %v", ip)
		}
	}
	t.Log(ips)
}
