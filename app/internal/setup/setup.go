// Package setup 是提權後的準備步驟。所有會動到系統的動作都經由 System，測試時換成假的。
package setup

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"koudaimic/internal/config"
)

const (
	RuleName  = "KoudaiMic"
	installer = "VBCABLE_Setup_x64.exe"
	maxUnzip  = 64 << 20
)

// 提權程序用結束代碼把結果告訴原本的程序。
const (
	ExitOK       = 0
	ExitDriver   = 11
	ExitFirewall = 12
)

type System interface {
	CableInstalled() bool
	// SecureTempDir 建立只有系統管理員能寫入的隨機目錄。
	SecureTempDir() (string, error)
	// Run 執行程式並等它結束。cmdline 是引號已處理好的參數。
	Run(exe, cmdline, dir string) error
	Netsh() string
	Logf(format string, args ...any)
}

// Elevated 在系統管理員權限下執行，回傳結束代碼。
func Elevated(s System, exe string, payload func() ([]byte, error)) int {
	if s.CableInstalled() {
		s.Logf("VB-CABLE 已安裝，略過")
	} else if err := installCable(s, payload); err != nil {
		s.Logf("安裝 VB-CABLE 失敗：%v", err)
		return ExitDriver
	}
	if err := AddFirewallRule(s, exe); err != nil {
		s.Logf("加入防火牆規則失敗：%v", err)
		return ExitFirewall
	}
	return ExitOK
}

func installCable(s System, payload func() ([]byte, error)) error {
	b, err := payload()
	if err != nil {
		return err
	}
	dir, err := s.SecureTempDir()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = Unzip(b, dir); err != nil {
		return err
	}
	return s.Run(filepath.Join(dir, installer), "-i -h", dir)
}

// Unzip 解壓縮到 dir，任何想跳出 dir 的路徑都會讓整個動作失敗。
func Unzip(b []byte, dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return err
	}
	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if !filepath.IsLocal(filepath.FromSlash(name)) || strings.Contains(name, ":") {
			return fmt.Errorf("安裝包含有不安全的路徑：%q", f.Name)
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if f.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
			if err = os.MkdirAll(path, 0o700); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return fmt.Errorf("安裝包含有非一般檔案：%q", f.Name)
		}
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		n, err := extract(f, path, maxUnzip-total)
		if err != nil {
			return err
		}
		total += n
	}
	return nil
}

func extract(f *zip.File, path string, limit int64) (int64, error) {
	in, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = errors.New("安裝包解開後太大")
	}
	return n, err
}

// AddRuleArgs 只開放給同一個區網、這個 exe、這段 UDP port。
func AddRuleArgs(exe string) string {
	return fmt.Sprintf(`advfirewall firewall add rule name="%s" dir=in action=allow protocol=UDP localport=%d-%d program="%s" remoteip=localsubnet profile=any enable=yes`,
		RuleName, config.MinPort, config.MaxPort, exe)
}

func DeleteRuleArgs() string {
	return fmt.Sprintf(`advfirewall firewall delete rule name="%s"`, RuleName)
}

func AddFirewallRule(s System, exe string) error {
	if exe == "" || strings.ContainsAny(exe, "\"\r\n") {
		return errors.New("程式路徑不正確")
	}
	RemoveFirewallRule(s)
	return s.Run(s.Netsh(), AddRuleArgs(exe), "")
}

// RemoveFirewallRule 沒有同名規則時 netsh 會回傳失敗，這不算錯誤。
func RemoveFirewallRule(s System) {
	if err := s.Run(s.Netsh(), DeleteRuleArgs(), ""); err != nil {
		s.Logf("移除舊防火牆規則：%v", err)
	}
}
