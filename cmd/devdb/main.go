// devdb runs a Postgres for development on 127.0.0.1:5433, from the same
// binaries the store tests use, so no Postgres or Docker install is needed.
// Its data stays in ~/.config/ram-connect/postgres-data between runs. The
// first run writes ~/.config/ram-connect/dev.env (mode 0600) with the
// database URL and a fresh sealing key, which `make run` reads.
package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
)

const devPort = 5433

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("devdb stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	stateDirectory, err := ramRemoteDirectory()
	if err != nil {
		return err
	}
	password, err := devPassword(filepath.Join(stateDirectory, "dev.env"))
	if err != nil {
		return err
	}

	database := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V17).
		Port(devPort).
		Username("ram_remote").
		Password(password).
		Database("ram_remote").
		RuntimePath(filepath.Join(stateDirectory, "postgres-runtime")).
		DataPath(filepath.Join(stateDirectory, "postgres-data")).
		StartParameters(map[string]string{"listen_addresses": "127.0.0.1"}).
		StartTimeout(2 * time.Minute))
	if err := database.Start(); err != nil {
		return fmt.Errorf("starting postgres: %w", err)
	}
	logger.Info("Postgres for ram-connect is up; run `make run` in another terminal, Ctrl-C here to stop",
		"address", fmt.Sprintf("127.0.0.1:%d", devPort))

	waitForInterrupt()
	return database.Stop()
}

func ramRemoteDirectory() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding the home directory: %w", err)
	}
	directory := filepath.Join(home, ".config", "ram-connect")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", fmt.Errorf("making %s: %w", directory, err)
	}
	return directory, nil
}

// devPassword reads the database password from dev.env, writing the file
// first if this is the first run.
func devPassword(envPath string) (string, error) {
	if _, err := os.Stat(envPath); os.IsNotExist(err) {
		if err := writeDevEnv(envPath); err != nil {
			return "", err
		}
	}
	databaseURL, err := envValue(envPath, "RAM_CONNECT_DATABASE_URL")
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		return "", fmt.Errorf("reading the database URL in %s: %w", envPath, err)
	}
	password, _ := parsed.User.Password()
	return password, nil
}

func writeDevEnv(envPath string) error {
	password := rand.Text()
	sealingKey := make([]byte, 32)
	_, _ = rand.Read(sealingKey)
	contents := fmt.Sprintf("RAM_CONNECT_DATABASE_URL='postgres://ram_remote:%s@127.0.0.1:%d/ram_remote?sslmode=disable'\n"+
		"RAM_CONNECT_SEALING_KEY='%s'\n", password, devPort, base64.StdEncoding.EncodeToString(sealingKey))
	if err := os.WriteFile(envPath, []byte(contents), 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", envPath, err)
	}
	return nil
}

func envValue(envPath, name string) (string, error) {
	contents, err := os.ReadFile(envPath)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", envPath, err)
	}
	for _, line := range strings.Split(string(contents), "\n") {
		if value, found := strings.CutPrefix(line, name+"="); found {
			return strings.Trim(value, "'"), nil
		}
	}
	return "", fmt.Errorf("%s has no %s", envPath, name)
}

func waitForInterrupt() {
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)
	<-interrupts
}
