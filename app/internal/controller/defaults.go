package controller

import (
	"log"

	"koudaimic/internal/config"
)

// 預設裝置的切換與還原。原則：
//   - 先存檔再切換，當掉後下次啟動才還原得回來；
//   - 只在「現在的預設仍是 VB-CABLE」時才還原，使用者中途自己改過就不動。

type devices interface {
	Defaults() (config.Defaults, error)
	SetDefaultDevice(id string, role int) error
	IsCable(id string) bool
}

// engageMic 把三個角色的預設麥克風換成 mic，原本的記在 cfg.PrevMic。
func engageMic(d devices, cfg *config.Config, mic string, save func() error) error {
	if mic == "" || cfg.PrevMic != (config.Roles{}) {
		return nil
	}
	cur, err := d.Defaults()
	if err != nil {
		return err
	}
	var prev config.Roles
	for i, id := range cur.Recording {
		if id != "" && !d.IsCable(id) {
			prev[i] = id
		}
	}
	if prev == (config.Roles{}) {
		return nil
	}
	cfg.PrevMic = prev
	if err = save(); err != nil {
		cfg.PrevMic = config.Roles{}
		return err
	}
	for i, id := range prev {
		if id == "" {
			continue
		}
		if e := d.SetDefaultDevice(mic, i); e != nil {
			err = e
		}
	}
	return err
}

// releaseMic 還原 engageMic 換掉的麥克風。
func releaseMic(d devices, cfg *config.Config, save func() error) error {
	if cfg.PrevMic == (config.Roles{}) {
		return nil
	}
	cur, err := d.Defaults()
	if err != nil {
		return err // 保留 PrevMic，下次啟動再試
	}
	restore(d, cur.Recording, cfg.PrevMic)
	cfg.PrevMic = config.Roles{}
	return save()
}

// restoreDefaults 把 VB-CABLE 安裝程式搶走的預設喇叭與麥克風換回來。
func restoreDefaults(d devices, want config.Defaults) error {
	cur, err := d.Defaults()
	if err != nil {
		return err
	}
	restore(d, cur.Playback, want.Playback)
	restore(d, cur.Recording, want.Recording)
	return nil
}

func restore(d devices, cur, want config.Roles) {
	for i, id := range want {
		if id == "" || id == cur[i] || !d.IsCable(cur[i]) {
			continue
		}
		if err := d.SetDefaultDevice(id, i); err != nil {
			log.Printf("還原預設裝置失敗（角色 %d）：%v", i, err)
		}
	}
}
