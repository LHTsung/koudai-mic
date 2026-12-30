package setup

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"koudaimic/internal/vbcable"
)

type fake struct {
	dir       string
	installed bool
	fail      string // 命令列含這段文字時失敗
	runs      []string
	sawFiles  bool
}

func (f *fake) CableInstalled() bool           { return f.installed }
func (f *fake) SecureTempDir() (string, error) { return f.dir, os.MkdirAll(f.dir, 0o700) }
func (f *fake) Netsh() string                  { return "netsh.exe" }
func (f *fake) Logf(string, ...any)            {}
func (f *fake) Run(exe, args, dir string) error {
	line := filepath.Base(exe) + " " + args
	f.runs = append(f.runs, line)
	if strings.HasPrefix(line, installer) {
		_, err := os.Stat(exe)
		f.sawFiles = err == nil && dir == f.dir
	}
	if f.fail != "" && strings.Contains(line, f.fail) {
		return errors.New("失敗")
	}
	return nil
}

func makeZip(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, n := range names {
		f, err := w.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte("x"))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const exe = `D:\我的 工具\Koudai Mic\KoudaiMic.exe`

func TestElevatedFullInstall(t *testing.T) {
	f := &fake{dir: filepath.Join(t.TempDir(), "secure")}
	if code := Elevated(f, exe, func() ([]byte, error) { return makeZip(t, installer, "driver.sys"), nil }); code != ExitOK {
		t.Fatal(code)
	}
	want := []string{
		installer + " -i -h",
		`netsh.exe advfirewall firewall delete rule name="KoudaiMic"`,
		`netsh.exe advfirewall firewall add rule name="KoudaiMic" dir=in action=allow protocol=UDP localport=47810-47830 program="` + exe + `" remoteip=localsubnet profile=any enable=yes`,
	}
	if strings.Join(f.runs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("執行順序不對：\n%s", strings.Join(f.runs, "\n"))
	}
	if !f.sawFiles {
		t.Fatal("執行安裝程式時檔案不在暫存目錄")
	}
	if _, err := os.Stat(f.dir); !os.IsNotExist(err) {
		t.Fatal("暫存目錄沒有刪除")
	}
}

func TestElevatedSkipsInstalledCable(t *testing.T) {
	f := &fake{installed: true, fail: "delete rule"} // 沒有舊規則時 delete 會失敗，不該影響結果
	if code := Elevated(f, exe, func() ([]byte, error) { t.Fatal("不該讀安裝包"); return nil, nil }); code != ExitOK || len(f.runs) != 2 {
		t.Fatalf("%d %v", code, f.runs)
	}
}

func TestElevatedFailures(t *testing.T) {
	good := func() ([]byte, error) { return makeZip(t, installer), nil }
	f := &fake{dir: filepath.Join(t.TempDir(), "a"), fail: "-i -h"}
	if code := Elevated(f, exe, good); code != ExitDriver || len(f.runs) != 1 {
		t.Fatalf("安裝失敗時應停止：%d %v", code, f.runs)
	}
	if _, err := os.Stat(f.dir); !os.IsNotExist(err) {
		t.Fatal("失敗時暫存目錄也要刪除")
	}
	f = &fake{installed: true, fail: "add rule"}
	if code := Elevated(f, exe, good); code != ExitFirewall {
		t.Fatal(code)
	}
	f = &fake{installed: true}
	if code := Elevated(f, `C:\a" & calc.exe`, good); code != ExitFirewall || len(f.runs) != 0 {
		t.Fatal("含引號的路徑應拒絕")
	}
}

func TestUnzipRejectsEscapes(t *testing.T) {
	for _, name := range []string{"../evil.exe", `..\evil.exe`, "/evil.exe", `C:\evil.exe`, "a/../../evil.exe", "file.txt:stream", "NUL"} {
		root := t.TempDir()
		dir := filepath.Join(root, "in")
		_ = os.Mkdir(dir, 0o700)
		if err := Unzip(makeZip(t, name), dir); err == nil {
			t.Errorf("%q 應該被拒絕", name)
		}
		if files, _ := os.ReadDir(root); len(files) != 1 {
			t.Errorf("%q 寫到外面去了", name)
		}
	}
}

func TestRealPackage(t *testing.T) {
	b, err := vbcable.Zip()
	if err != nil {
		t.Fatalf("請先執行 env.ps1 或 build.ps1：%v", err)
	}
	dir := t.TempDir()
	if err = Unzip(b, dir); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, installer)); err != nil || st.Size() != 937728 {
		t.Fatal("官方安裝包裡找不到安裝程式")
	}
}
