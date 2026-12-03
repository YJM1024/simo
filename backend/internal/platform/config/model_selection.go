package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const ModelSelectionFile = "model.local.json"

var modelNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)

// ModelSelection is persisted separately from provisioned provider credentials.
type ModelSelection struct {
	Mode string `json:"mode"`
	Name string `json:"name"`
}

func (s ModelSelection) Validate() error {
	if s.Mode != ModelMock && s.Mode != ModelReal {
		return errors.New("模型模式必须是 mock 或 real")
	}
	if !modelNamePattern.MatchString(s.Name) {
		return errors.New("模型名必须为 1 至 128 个字母、数字或模型标识符字符")
	}
	return nil
}

func ReadModelSelection(home string) (ModelSelection, error) {
	raw, err := os.ReadFile(filepath.Join(home, ModelSelectionFile))
	if err != nil {
		return ModelSelection{}, err
	}
	var selection ModelSelection
	if err := json.Unmarshal(raw, &selection); err != nil {
		return ModelSelection{}, err
	}
	return selection, selection.Validate()
}

func SaveModelSelection(home string, selection ModelSelection) error {
	if err := selection.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	return WritePrivateFile(filepath.Join(home, ModelSelectionFile), raw)
}

// WritePrivateFile replaces a local setting after its bytes have reached the
// filesystem. A reader sees either the previous file or the complete new file.
func WritePrivateFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".simo-setting-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return replaceFile(tmp.Name(), path)
}

func loadModelSelection(cfg *Config) error {
	selection, err := ReadModelSelection(cfg.Home)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取本地模型设置失败: %w", err)
	}
	cfg.ModelMode, cfg.LLM.Model = selection.Mode, selection.Name
	return nil
}

func modelModeEnvLocked() bool {
	if strings.TrimSpace(os.Getenv("SIMO_MODEL")) != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SIMO_LLM"))) {
	case "mock", "real", "deepseek":
		return true
	}
	return false
}
