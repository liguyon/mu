package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/liguyon/mu/internal/config"
)

const (
	configExamplePath = "./config.example.toml"
	allowExamplePath  = "./allow.example.toml"
)

func generateConfig(args []string, output io.Writer) error {
	if len(args) != 0 {
		return errors.New("mu generate-config accepts no arguments. See mu generate-config --help")
	}
	configExample, allowExample, err := config.Examples()
	if err != nil {
		return err
	}
	if err := writeExample(configExamplePath, configExample); err != nil {
		return err
	}
	if err := writeExample(allowExamplePath, allowExample); err != nil {
		return errors.Join(err, os.Remove(configExamplePath))
	}
	if _, err := fmt.Fprintln(output, configExamplePath+"\n"+allowExamplePath); err != nil {
		return fmt.Errorf("report generated paths: %w", err)
	}
	return nil
}

func writeExample(path, content string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(content)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return errors.Join(fmt.Errorf("complete %s: %w", path, err), os.Remove(path))
	}
	return nil
}
