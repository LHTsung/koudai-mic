// Package logx 寫本機 log，超過 1 MB 就輪替一次。不可傳入密碼、私鑰或連線網址。
package logx

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
)

const maxSize = 1 << 20

type file struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

func (l *file) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return len(b), nil
	}
	if l.size+int64(len(b)) > maxSize {
		l.f.Close()
		_ = os.Remove(l.path + ".1")
		_ = os.Rename(l.path, l.path+".1")
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(b)
	l.size += int64(n)
	return n, err
}

func (l *file) open() (err error) {
	l.f, err = os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		l.f = nil
		return err
	}
	if st, serr := l.f.Stat(); serr == nil {
		l.size = st.Size()
	}
	return nil
}

func (l *file) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// Open 把標準 log 導到 path。開不了檔案時仍可正常執行，只是沒有紀錄。
func Open(path string) io.Closer {
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	l := &file{path: path}
	if l.open() != nil {
		log.SetOutput(io.Discard)
	} else {
		log.SetOutput(l)
	}
	return l
}
