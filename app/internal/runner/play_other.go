//go:build !windows

package runner

import "errors"

func play(string, func([]float32, int)) (func(), error) {
	return nil, errors.New("只有 Windows 版能指定播放裝置")
}
