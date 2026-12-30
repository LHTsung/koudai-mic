//go:build !windows

package link

import (
	"net"
	"os"
	"strings"
)

// Interfaces 列出要放進 QR code 的區網 IPv4。
func Interfaces() ([]net.IP, error) {
	gateways := map[string]bool{}
	if b, err := os.ReadFile("/proc/net/route"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) > 3 && f[1] == "00000000" {
				gateways[f[0]] = true
			}
		}
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var list []Address
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || Excluded(i.Name) {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ip, _, err := net.ParseCIDR(a.String()); err == nil {
				list = append(list, Address{ip, gateways[i.Name], i.Index})
			}
		}
	}
	return Sort(list), nil
}
