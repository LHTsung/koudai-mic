package runner

import "koudaimic/internal/platform"

func play(name string, fill func([]float32, int)) (func(), error) {
	dev, err := platform.FindRender(name)
	if err != nil {
		return nil, err
	}
	p := platform.Play(func() (string, error) { return dev, nil }, fill, func(error) {})
	return p.Close, nil
}
