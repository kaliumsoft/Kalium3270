// Command k3270 is a small 3270 client for the local terminal. Ctrl+] quits.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	kalium3270 "github.com/kaliumsoft/Kalium3270"
	"github.com/kaliumsoft/Kalium3270/vt"
	"golang.org/x/term"
	"golang.org/x/text/encoding/charmap"
)

const quitKey = 0x1d // Ctrl+]

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "k3270:", err)
		os.Exit(1)
	}
}

func run() error {
	useTLS := flag.Bool("tls", false, "connect with TLS (certificates are verified)")
	startTLS := flag.Bool("starttls", false, "require a Telnet STARTTLS upgrade (certificates are verified)")
	rowsFlag := flag.Int("rows", 0, "alternate screen rows (requires -cols)")
	colsFlag := flag.Int("cols", 0, "alternate screen columns (requires -rows)")
	typeahead := flag.Bool("typeahead", false, "queue keyboard input while waiting for the host")
	model := flag.Int("model", 2, "3270 model: 2, 3, 4 or 5")
	lu := flag.String("lu", "", "logical unit name")
	codepage := flag.String("codepage", "037", "host code page: 037, 1047 or 1140")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: k3270 [flags] host:port   (Ctrl+] quits)")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if *useTLS && *startTLS {
		return fmt.Errorf("use either -tls or -starttls")
	}
	cfg := kalium3270.Config{Address: flag.Arg(0), Model: *model, LUName: *lu,
		StartTLS: *startTLS, Rows: *rowsFlag, Cols: *colsFlag, Typeahead: *typeahead}
	cfg.CodePage = map[string]*charmap.Charmap{
		"037": charmap.CodePage037, "1047": charmap.CodePage1047, "1140": charmap.CodePage1140,
	}[*codepage]
	if cfg.CodePage == nil {
		return fmt.Errorf("unknown code page %q", *codepage)
	}
	if *useTLS {
		cfg.TLS = &tls.Config{}
	}

	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	ctx, done := context.WithTimeout(stop, 30*time.Second)
	defer done()
	s, err := kalium3270.Dial(ctx, cfg)
	if err != nil {
		return err
	}
	defer s.Close()

	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	state, err := term.MakeRaw(in)
	if err != nil {
		return fmt.Errorf("stdin is not a terminal: %w", err)
	}
	defer term.Restore(in, state)

	cols, rows, _ := term.GetSize(out)
	t := vt.New(s, uint16(rows), uint16(cols))
	go func() {
		<-stop.Done()
		t.Close()
	}()
	go func() { // polling works on every platform, unlike SIGWINCH
		for range time.Tick(300 * time.Millisecond) {
			if c, r, err := term.GetSize(out); err == nil && (c != cols || r != rows) {
				cols, rows = c, r
				t.Resize(uint16(r), uint16(c))
			}
		}
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n == 1 && buf[0] == quitKey {
				t.Close()
				return
			}
			if _, err := t.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	// Ends after the session does, once the terminal has been restored.
	if _, err := io.Copy(os.Stdout, t); err != nil {
		return err
	}
	return t.Wait()
}
