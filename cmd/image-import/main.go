// Command image-import verifies a local QCOW2 file and stores it by SHA-256.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/dev-gopi/mycloud/internal/modules/images"
)

func main() {
	source := flag.String("source", "", "path to a QCOW2 image file")
	storeDir := flag.String("store-dir", os.Getenv("IMAGE_STORE_DIR"), "content-addressed image store directory")
	flag.Parse()
	if *source == "" {
		fmt.Fprintln(os.Stderr, "usage: image-import --source /path/to/image.qcow2 [--store-dir /path/to/store]")
		os.Exit(2)
	}
	if *storeDir == "" {
		appEnv := strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV")))
		if appEnv == "" || appEnv == "development" {
			*storeDir = ".dev/image-store"
		} else {
			*storeDir = "/var/lib/mycloud/image-store"
		}
	}
	store, err := images.NewFileStore(*storeDir)
	if err != nil {
		fatal(err)
	}
	blob, err := store.ImportValidated(context.Background(), *source, validateQCOW2)
	if err != nil {
		fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(blob); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

// validateQCOW2 asks QEMU to parse the image and run its read-only consistency
// checker before the bytes enter the trusted content-addressed store.
func validateQCOW2(ctx context.Context, sourcePath string) error {
	binary, err := exec.LookPath("qemu-img")
	if err != nil {
		return fmt.Errorf("qemu-img is required to validate machine images; install the QEMU utilities package")
	}
	infoCommand := exec.CommandContext(ctx, binary, "info", "--output=json", sourcePath)
	infoOutput, err := infoCommand.CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-img could not inspect the source image: %s", strings.TrimSpace(string(infoOutput)))
	}
	if err := validateQEMUInfo(infoOutput); err != nil {
		return err
	}
	checkCommand := exec.CommandContext(ctx, binary, "check", "-q", "-f", images.FormatQCOW2, sourcePath)
	checkOutput, err := checkCommand.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(checkOutput))
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("qemu-img reported an invalid or inconsistent QCOW2 image: %s", message)
	}
	return nil
}

func validateQEMUInfo(output []byte) error {
	var info struct {
		Format          string `json:"format"`
		BackingFilename string `json:"backing-filename"`
		DataFile        string `json:"data-file"`
		VirtualSize     int64  `json:"virtual-size"`
	}
	if err := json.Unmarshal(output, &info); err != nil {
		return fmt.Errorf("parse qemu-img inspection output: %w", err)
	}
	if info.Format != images.FormatQCOW2 {
		return fmt.Errorf("source image format is %q; only QCOW2 is supported", info.Format)
	}
	if info.BackingFilename != "" {
		return fmt.Errorf("source image depends on backing file %q; import a standalone image", info.BackingFilename)
	}
	if info.DataFile != "" {
		return fmt.Errorf("source image depends on external data file %q; import a self-contained image", info.DataFile)
	}
	if info.VirtualSize <= 0 {
		return fmt.Errorf("qemu-img reported an invalid virtual image size")
	}
	return nil
}
