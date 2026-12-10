package profile_test

import (
	"os"
	"path/filepath"

	"github.com/thedataflows/dotdrift/internal/profile"
)

func loadModuleConfig(dir string) (*profile.ModuleConfig, error) {
	modToml := filepath.Join(dir, "module.toml")
	if _, err := os.Stat(modToml); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var cfg profile.ModuleConfig
	if err := profile.DecodeModuleTOMLFile(modToml, &cfg); err != nil {
		return nil, err
	}
	id := cfg.ID
	if id == "" {
		id = filepath.Base(dir)
	}
	if err := profile.ValidateWhen(id, cfg.When); err != nil {
		return nil, err
	}
	return &cfg, nil
}
