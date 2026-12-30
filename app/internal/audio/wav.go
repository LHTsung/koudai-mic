// Package audio 是與平台無關的播放緩衝、補音與時鐘漂移補償。
package audio

import (
	"encoding/binary"
	"math"
	"os"
	"sync"
)

type WAV struct {
	mu sync.Mutex
	f  *os.File
	n  uint32
}

func NewWAV(path string) (*WAV, error) {
	f, e := os.Create(path)
	if e != nil {
		return nil, e
	}
	w := &WAV{f: f}
	_, e = f.Write(make([]byte, 44))
	return w, e
}
func (w *WAV) Write(p []float32) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := make([]byte, len(p)*2)
	for i, v := range p {
		binary.LittleEndian.PutUint16(b[i*2:], uint16(int16(math.Round(float64(max(-1, min(1, v)))*32767))))
	}
	n, e := w.f.Write(b)
	w.n += uint32(n)
	return e
}
func (w *WAV) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := make([]byte, 44)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], 36+w.n)
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 48000)
	binary.LittleEndian.PutUint32(b[28:], 96000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], w.n)
	_, e := w.f.WriteAt(b, 0)
	ce := w.f.Close()
	if e != nil {
		return e
	}
	return ce
}
