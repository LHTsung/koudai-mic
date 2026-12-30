package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadCreatesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	a, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Validate(); err != nil || !a.AutoDefault || a.UDPPort != MinPort {
		t.Fatalf("預設值不對：%v", err)
	}
	b, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if *a != *b {
		t.Fatal("第二次讀到的設定不同")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".config-*"))
	if len(left) != 0 {
		t.Fatalf("留下暫存檔：%v", left)
	}
}

func TestRotateChangesEverything(t *testing.T) {
	a, _ := fresh()
	b := *a
	if err := b.Rotate(); err != nil {
		t.Fatal(err)
	}
	if a.Ufrag == b.Ufrag || a.Pwd == b.Pwd || a.Certificate == b.Certificate || a.PrivateKey == b.PrivateKey {
		t.Fatal("更換後仍有相同的內容")
	}
}

func TestCorruptFileIsRebuilt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{壞掉"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(path); err != nil || c.Validate() != nil {
		t.Fatalf("應該重建：%v", err)
	}
}

// 連線資料壞了，也不能把「待還原的麥克風」一起弄丟。
func TestRebuildKeepsRestoreInfo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c, _ := fresh()
	c.Pwd, c.AutoDefault, c.PrevMic, c.FirewallExe = "x", false, Roles{"a", "b", "c"}, `C:\k.exe`
	b, _ := json.Marshal(c)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got.Validate() != nil {
		t.Fatal(err)
	}
	if got.AutoDefault || got.PrevMic != c.PrevMic || got.FirewallExe != c.FirewallExe {
		t.Fatalf("遺失欄位：%+v", got.PrevMic)
	}
}

func TestSaveReplacesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c, _ := Load(path)
	c.UDPPort = 47815
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"udpPort": 47815`) {
		t.Fatal("沒有寫入新值")
	}
}
