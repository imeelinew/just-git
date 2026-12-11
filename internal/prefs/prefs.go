package prefs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/imeelinew/ship/internal/llm"
)

type data struct {
	Languages map[string]string `json:"languages"`
}

func path() (string, error) {
	dir, err := llm.HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "prefs.json"), nil
}

func load() (data, error) {
	p, err := path()
	if err != nil {
		return data{}, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return data{Languages: map[string]string{}}, nil
		}
		return data{}, err
	}
	var d data
	if err := json.Unmarshal(raw, &d); err != nil {
		return data{Languages: map[string]string{}}, nil
	}
	if d.Languages == nil {
		d.Languages = map[string]string{}
	}
	return d, nil
}

func GetLanguage(repoRoot string) string {
	d, err := load()
	if err != nil {
		return ""
	}
	return d.Languages[repoRoot]
}

func SetLanguage(repoRoot, lang string) error {
	p, err := path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	d, err := load()
	if err != nil {
		return err
	}
	d.Languages[repoRoot] = llm.NormalizeLanguage(lang)
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(p), "prefs-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, p)
}
