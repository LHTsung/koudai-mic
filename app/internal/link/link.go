// Package link 產生 QR code 內的連線網址。網址等同密碼，不可寫進 log。
package link

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"sort"
	"strings"

	"koudaimic/internal/config"

	"github.com/skip2/go-qrcode"
)

const maxIPs = 4

func URL(page string, c *config.Config, ips []net.IP, name string) string {
	b, _ := pem.Decode([]byte(c.Certificate))
	fp := sha256.Sum256(b.Bytes)
	hs := make([]string, 0, len(ips))
	for _, ip := range ips {
		if v := ip.To4(); v != nil {
			hs = append(hs, hex.EncodeToString(v))
		}
	}
	enc := base64.RawURLEncoding
	return fmt.Sprintf("%s#1.%s.%s.%s.%d.%s.%s", strings.Split(page, "#")[0], c.Ufrag, c.Pwd,
		enc.EncodeToString(fp[:]), c.UDPPort, strings.Join(hs, "-"), enc.EncodeToString([]byte(name)))
}

// qrSize 是 ui/index.html 顯示 QR code 的邊長（CSS px）。
const qrSize = 264

// QR 回傳 PNG 的 data URI。每一格都是整數像素，畫面不縮放時格子大小才會一致、比較好掃；
// 四周留白由圖片剩餘的邊與頁面上的白框一起提供。
func QR(url string) (string, error) {
	q, err := qrcode.New(url, qrcode.Medium)
	if err != nil {
		return "", err
	}
	q.DisableBorder = true
	cells := q.Bitmap()
	scale := max(1, qrSize/len(cells))
	size := max(qrSize, scale*len(cells))
	margin := (size - scale*len(cells)) / 2
	img := image.NewPaletted(image.Rect(0, 0, size, size), color.Palette{color.White, color.Black})
	for y, row := range cells {
		for x, dark := range row {
			if !dark {
				continue
			}
			for dy := range scale {
				for dx := range scale {
					img.SetColorIndex(margin+x*scale+dx, margin+y*scale+dy, 1)
				}
			}
		}
	}
	var b bytes.Buffer
	if err = png.Encode(&b, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes()), nil
}

// Private 只認 RFC 1918 位址；169.254/16 與 Tailscale 的 100.64/10 都不算。
func Private(ip net.IP) bool { return ip.To4() != nil && ip.IsPrivate() }

// Excluded 依名稱濾掉虛擬網卡，手機連不到它們。
func Excluded(name string) bool {
	n := strings.ToLower(name)
	for _, v := range []string{"vethernet", "wsl", "vmware", "virtualbox", "tailscale", "zerotier"} {
		if strings.Contains(n, v) {
			return true
		}
	}
	return false
}

type Address struct {
	IP      net.IP
	Gateway bool
	Index   int
}

// Sort 把有預設閘道的排前面，去掉重複與非私有位址，最多留 4 個。
func Sort(in []Address) []net.IP {
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].Gateway != in[j].Gateway {
			return in[i].Gateway
		}
		return in[i].Index < in[j].Index
	})
	out := []net.IP{}
	seen := map[string]bool{}
	for _, a := range in {
		if !Private(a.IP) || seen[a.IP.String()] {
			continue
		}
		seen[a.IP.String()] = true
		if out = append(out, a.IP.To4()); len(out) == maxIPs {
			break
		}
	}
	return out
}
