// Package vbcable 內嵌 VB-Audio 原封不動的 VB-CABLE 安裝包。
package vbcable

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
)

const (
	name   = "VBCABLE_Driver_Pack46.zip"
	SHA256 = "bc44e8974191a5a2427d6c979e2dab08dbb09925f3f435dfa2f0ba3e45b6eb90"
)

//go:embed payload/*
var payload embed.FS

// Zip 回傳安裝包，內容與官方版本不符時回傳錯誤。
func Zip() ([]byte, error) {
	b, err := payload.ReadFile("payload/" + name)
	if err != nil {
		return nil, errors.New("這個版本沒有內嵌 VB-CABLE，請用 build.ps1 建置")
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != SHA256 {
		return nil, errors.New("VB-CABLE 安裝包的 SHA-256 不符")
	}
	return b, nil
}
