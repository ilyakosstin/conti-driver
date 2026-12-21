package main

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const instructionsDir = "/etc/conti/instructions"

func writeAgentInstructions(out io.Writer, directory string) error {
	sources, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, source := range sources {
		name := source.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			return err
		}
		if _, err := out.Write(content); err != nil {
			return err
		}
	}
	return nil
}

func showAgentInstructions(w http.ResponseWriter, _ *http.Request) {
	var content bytes.Buffer
	if err := writeAgentInstructions(&content, instructionsDir); err != nil {
		fail(w, http.StatusInternalServerError, "Не удалось прочитать инструкции OpenCode")
		return
	}
	jsonResponse(w, http.StatusOK, map[string]string{"markdown": content.String()})
}
