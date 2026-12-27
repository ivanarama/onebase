package project

import (
	"errors"
	"fmt"
	"github.com/ivantit66/onebase/internal/fsmode"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Scaffold creates a minimal onebase project structure in dir.
func Scaffold(dir, name string) error {
	dirs := []string{"config", "catalogs", "documents", "registers", "reports", "src"}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(dir, d), fsmode.Dir); err != nil {
			return err
		}
	}

	// Создаём только пустую валидную конфигурацию: каталог структуры + app.yaml.
	// Демонстрационные объекты (Контрагент/Счёт) намеренно НЕ создаются — раньше
	// они подмешивались как «рудименты» в новые и импортируемые конфигурации
	// (issue #16). Пустая конфигурация — чистый старт, как пустая ИБ в 1С.
	return scaffoldAppConfig(dir, name)
}

func scaffoldAppConfig(dir, name string) error {
	config := struct {
		Name    string
		Version string
	}{Name: name, Version: "1.0"}
	data, err := yaml.Marshal(config)
	if err != nil {
		return err
	}
	return WriteScaffoldFile(filepath.Join(dir, "config", "app.yaml"), string(data))
}

// WriteScaffoldFile creates a missing project file and preserves existing user content.
func WriteScaffoldFile(path, content string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fsmode.File)
	if errors.Is(err, os.ErrExist) {
		info, statErr := os.Stat(path)
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s: expected a regular project file", path)
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(content)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
