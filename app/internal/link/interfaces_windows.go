package link

import (
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 軟體 VPN 的介面類型：PPP、loopback、prop virtual（WireGuard、NordLynx）、tunnel。
var virtualTypes = map[uint32]bool{23: true, 24: true, 53: true, 131: true}

// Interfaces 列出要放進 QR code 的區網 IPv4。
func Interfaces() ([]net.IP, error) {
	size := uint32(16 << 10)
	var buf []byte
	for {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0,
			(*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil, err
		}
	}
	var list []Address
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if a.OperStatus != windows.IfOperStatusUp || virtualTypes[a.IfType] ||
			Excluded(windows.UTF16PtrToString(a.FriendlyName)) || Excluded(windows.UTF16PtrToString(a.Description)) {
			continue
		}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if ip := u.Address.IP().To4(); ip != nil {
				list = append(list, Address{append(net.IP(nil), ip...), a.FirstGatewayAddress != nil, int(a.IfIndex)})
			}
		}
	}
	return Sort(list), nil
}
