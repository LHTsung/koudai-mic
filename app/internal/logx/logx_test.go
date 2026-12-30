package logx

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "k.log")
	c := Open(path)
	defer log.SetOutput(os.Stderr)
	line := strings.Repeat("x", 1000)
	for range 2500 {
		log.Print(line)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + ".1"} {
		if st, err := os.Stat(p); err != nil || st.Size() > maxSize || st.Size() == 0 {
			t.Fatalf("%s：%v", p, err)
		}
	}
	log.Print("關閉後再寫也不該出錯")
}
