//go:build windows

package platform

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func dev(id, name string, active bool) Device {
	return Device{ID: id, Name: name + " (VB-Audio Virtual Cable)", Interface: "VB-Audio Virtual Cable", Active: active}
}

func TestPickCable(t *testing.T) {
	out := []Device{{ID: "m", Name: "麥克風 (USB)", Active: true}, dev("co", "CABLE Output", true)}
	speaker := Device{ID: "s", Name: "喇叭 (Realtek)", Active: true}
	c := pickCable([]Device{speaker, dev("16", "CABLE In 16ch", true), dev("ci", "CABLE Input", true)}, out)
	if c.RenderID != "ci" || c.MicID != "co" || c.MicName != "CABLE Output (VB-Audio Virtual Cable)" || !c.Ready() {
		t.Fatalf("%+v", c)
	}
	c = pickCable([]Device{speaker, dev("16", "CABLE In 16ch", true), dev("ci", "CABLE Input", false)}, out)
	if c.RenderID != "16" || !c.Ready() {
		t.Fatalf("CABLE Input 停用時應改用 16ch：%+v", c)
	}
	c = pickCable([]Device{speaker, dev("ci", "CABLE Input", false)}, out)
	if c.Ready() || !c.Disabled {
		t.Fatalf("應回報停用：%+v", c)
	}
	if c = pickCable([]Device{speaker, dev("ci", "手機聲音", true)}, out); c.RenderID != "ci" {
		t.Fatalf("改過名稱也要認得：%+v", c)
	}
	if c = pickCable([]Device{speaker}, nil); c.Ready() || c.Disabled {
		t.Fatalf("沒安裝：%+v", c)
	}
}

func TestRuleMatches(t *testing.T) {
	const exe = `D:\Tools\KoudaiMic.exe`
	const rule = `v2.33|Action=Allow|Active=TRUE|Dir=In|Protocol=17|LPort2_10=47810-47830|RA4=LocalSubnet|RA6=LocalSubnet|App=d:\TOOLS\KoudaiMic.exe|Name=KoudaiMic|`
	if !ruleMatches(rule, exe) {
		t.Fatal("應該符合（路徑不分大小寫）")
	}
	for _, r := range []string{
		`v2.33|Action=Block|Active=TRUE|Dir=In|App=` + exe + `|Name=KoudaiMic|`,
		`v2.33|Action=Allow|Active=FALSE|Dir=In|App=` + exe + `|Name=KoudaiMic|`,
		`v2.33|Action=Allow|Active=TRUE|Dir=In|App=D:\Other\KoudaiMic.exe|Name=KoudaiMic|`,
		`v2.33|Action=Allow|Active=TRUE|Dir=In|App=` + exe + `|Name=Other|`,
	} {
		if ruleMatches(r, exe) {
			t.Errorf("不該符合：%s", r)
		}
	}
}

// 以下都是唯讀，確認 COM 介面的定義和這台 Windows 對得上。
func TestReadOnlySystemAccess(t *testing.T) {
	w := &Windows{}
	if _, _, err := ListDevices(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Defaults(); err != nil {
		t.Fatal(err)
	}
	if rules, err := firewallRules(); err != nil || len(rules) == 0 {
		t.Fatalf("讀不到防火牆規則：%v", err)
	}
	if w.BootID() == "" {
		t.Fatal("沒有開機編號")
	}
	if _, err := os.Stat(w.Netsh()); err != nil {
		t.Fatal(err)
	}
}

// 只呼叫 IPolicyConfig 的 GetMixFormat 來驗證 CLSID 與 IID，不變更任何設定。
func TestPolicyConfigInterfaceExists(t *testing.T) {
	d, err := (&Windows{}).Defaults()
	if err != nil {
		t.Fatal(err)
	}
	if d.Playback[0] == "" {
		t.Skip("這台電腦沒有播放裝置")
	}
	err = withCOM(func() error {
		pc, err := createInstance(clsidPolicyConfig, iidPolicyConfig)
		if err != nil {
			return err
		}
		defer pc.release()
		var f *waveFormat
		if err = pc.call(3, uintptr(unsafe.Pointer(ptr(d.Playback[0]))), uintptr(unsafe.Pointer(&f))); err != nil {
			return err
		}
		defer windows.CoTaskMemFree(unsafe.Pointer(f))
		if f.samplesPerSec < 8000 || f.channels == 0 {
			t.Errorf("格式不合理：%+v", *f)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSecureDirIsExclusive(t *testing.T) {
	base := t.TempDir()
	dir, err := secureDir(base, "D:P(A;OICI;FA;;;WD)") // 測試不是管理員，換成自己刪得掉的權限
	if err != nil || filepath.Dir(dir) != base {
		t.Fatal(dir, err)
	}
	if _, err = windows.SecurityDescriptorFromString(secureSDDL); err != nil {
		t.Fatal(err)
	}
}

func TestSpread(t *testing.T) {
	out := []float32{9, 9, 9, 9, 9, 9, 9, 9}
	spread(out, []float32{.5, -.5}, 4)
	for i, want := range []float32{.5, .5, 0, 0, -.5, -.5, 0, 0} {
		if out[i] != want {
			t.Fatal(out)
		}
	}
}

func TestRunPassesQuotedArguments(t *testing.T) {
	if err := (&Windows{}).Run((&Windows{}).Netsh(), "advfirewall firewall show rule name=\"沒有 這條規則\"", ""); err == nil {
		t.Fatal("查不到規則時 netsh 應回傳失敗")
	}
	cmd := filepath.Join(filepath.Dir((&Windows{}).Netsh()), "cmd.exe")
	if err := (&Windows{}).Run(cmd, `/c if "a b"=="a b" exit 0`, ""); err != nil {
		t.Fatal(err)
	}
}
