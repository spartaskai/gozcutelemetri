// Command gozcutelemetri collects metrics and access-log statistics from servers and shows them in a
// web panel. The same program is the agent and the server.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/spartaskai/gozcutelemetri/internal/config"
	"github.com/spartaskai/gozcutelemetri/internal/core/services"
	"github.com/spartaskai/gozcutelemetri/internal/server"
	"github.com/spartaskai/gozcutelemetri/internal/store/sqlite"
)

// version is set at build time.
var version = "dev"

const usage = `Usage: gozcutelemetri <command> [-config file]

  agent                               read logs and metrics and send them to the server
  server                              receive data and show the panel
  add-server -name web-1              register a server and print the key for its agent
  add-server -name web-1 -replace-key replace the key of a registered server
  set-password                        set the password of the panel
  test-alert                          send a test alert to the webhook
  version

The agent reads /etc/gozcutelemetri/agent.yaml, every other command /etc/gozcutelemetri/server.yaml.
`

const (
	agentConfig  = "/etc/gozcutelemetri/agent.yaml"
	serverConfig = "/etc/gozcutelemetri/server.yaml"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "gozcutelemetri:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("a command is missing\n" + usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	defaultConfig := serverConfig
	if args[0] == "agent" {
		defaultConfig = agentConfig
	}
	path := flags.String("config", defaultConfig, "configuration file")
	name := flags.String("name", "", "name of the monitored server")
	replace := flags.Bool("replace-key", false, "give an existing server a new key")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] == "version" {
		_, err := fmt.Fprintln(out, version)
		return err
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	switch args[0] {
	case "agent":
		c, err := config.LoadAgent(*path)
		if err != nil {
			return err
		}
		return runAgent(ctx, c, log)
	case "server":
		c, err := config.LoadServer(*path)
		if err != nil {
			return err
		}
		return server.Run(ctx, c, log)
	case "add-server":
		return addServer(ctx, *path, *name, *replace, out)
	case "set-password":
		return setPassword(ctx, *path, in, out)
	case "test-alert":
		return testAlert(ctx, *path, out)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

// withAccess opens the database for a command. It works while the server is running.
func withAccess(ctx context.Context, path string, do func(*config.Server, *services.Access) error) (err error) {
	c, err := config.LoadServer(path)
	if err != nil {
		return err
	}
	store, err := sqlite.Open(ctx, c.DatabasePath())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	return do(c, services.NewAccess(store, store, time.Now))
}

func addServer(ctx context.Context, path, name string, replace bool, out io.Writer) error {
	if name == "" {
		return errors.New("-name is missing")
	}
	return withAccess(ctx, path, func(c *config.Server, access *services.Access) error {
		create := access.AddAgent
		if replace {
			create = access.ReplaceKey
		}
		key, err := create(ctx, name)
		if err != nil {
			return err
		}
		_, fingerprint, err := server.IngestCertificate(c)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "key:         %s\nfingerprint: %s\n\nThe key is not shown again.\n", key, fingerprint)
		return err
	})
}

func testAlert(ctx context.Context, path string, out io.Writer) error {
	c, err := config.LoadServer(path)
	if err != nil {
		return err
	}
	sender, err := server.AlertSender(c)
	if err != nil {
		return err
	}
	if sender == nil {
		return errors.New("alerts.webhook.url is not set")
	}
	answer, err := services.SendSample(ctx, sender, time.Now())
	if err != nil {
		return fmt.Errorf("test alert: %w", err)
	}
	_, err = fmt.Fprintf(out, "The receiver answered: %s\n", answer)
	return err
}

// readPassword asks on a terminal, without showing what is typed, and otherwise reads one line.
func readPassword(in io.Reader, out io.Writer) (string, error) {
	if file, ok := in.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		if _, err := fmt.Fprintf(out, "New panel password (at least %d characters): ", services.MinPassword); err != nil {
			return "", err
		}
		typed, err := term.ReadPassword(int(file.Fd()))
		if err != nil {
			return "", fmt.Errorf("read password: %w", err)
		}
		_, err = fmt.Fprintln(out)
		return string(typed), err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func setPassword(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	password, err := readPassword(in, out)
	if err != nil {
		return err
	}
	return withAccess(ctx, path, func(_ *config.Server, access *services.Access) error {
		if err := access.SetPassword(ctx, password); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "Password set. Everyone was signed out.")
		return err
	})
}
