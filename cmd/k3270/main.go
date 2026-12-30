// Command k3270 is a small 3270 client for the local terminal. Ctrl+] quits.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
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

func run() (err error) {
	useTLS := flag.Bool("tls", false, "connect with TLS (certificates are verified; self-signed certs are rejected)")
	startTLS := flag.Bool("starttls", false, "require a Telnet STARTTLS upgrade (certificates are verified; self-signed certs are rejected)")
	tlsMinVersion := flag.String("tls-min-version", "", "minimum TLS version: 1.0, 1.1, 1.2 or 1.3 (default 1.2; old OS versions only)")
	rowsFlag := flag.Int("rows", 0, "alternate screen rows (requires -cols)")
	colsFlag := flag.Int("cols", 0, "alternate screen columns (requires -rows)")
	typeahead := flag.Bool("typeahead", false, "queue keyboard input while waiting for the host")
	model := flag.Int("model", 2, "3270 model: 2, 3, 4 or 5")
	lu := flag.String("lu", "", "logical unit name, or comma-separated candidates")
	nullSpace := flag.Bool("null-space", false, "preserve embedded null positions and use trailing spaces for insertion")
	classic := flag.Bool("tn3270", false, "disable TN3270E")
	terminalType := flag.String("terminal-type", "", "override terminal identity")
	get := flag.String("get", "", "host file to download on Alt+t / Ctrl+A t")
	put := flag.String("put", "", "host file to upload on Alt+t / Ctrl+A t (requires -allow-put)")
	localFile := flag.String("file", "", "local transfer file (downloads never overwrite)")
	text := flag.Bool("text", false, "transfer UTF-8 text with host translation and CRLF")
	hostType := flag.String("host", "tso", "IND$FILE host: tso, vm, or cics")
	allowPut := flag.Bool("allow-put", false, "allow PUT to replace existing host data")
	printFile := flag.String("printer", "", "receive 3287 jobs into a new local file")
	associate := flag.Bool("associate", false, "associate printer with the terminal named by -lu")
	codepage := flag.String("codepage", "037", "host code page: 037, 1047, 1140, 930, 933, 935, 937 or 939")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: k3270 [flags] host:port   (Ctrl+] quits)")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if *get != "" && *put != "" || (*get != "" || *put != "") && (*localFile == "" || *printFile != "") || *localFile != "" && *get == "" && *put == "" {
		return fmt.Errorf("use either -get HOSTFILE -file LOCAL or -put HOSTFILE -file LOCAL; transfers and -printer are separate sessions")
	}
	if *put != "" && !*allowPut {
		return fmt.Errorf("PUT may replace host data; specify -allow-put to authorize it")
	}
	if *associate && *printFile == "" {
		return fmt.Errorf("-associate requires -printer")
	}
	if *useTLS && *startTLS {
		return fmt.Errorf("use either -tls or -starttls")
	}
	cfg := kalium3270.Config{Address: flag.Arg(0), Model: *model, LUName: *lu,
		StartTLS: *startTLS, Rows: *rowsFlag, Cols: *colsFlag, Typeahead: *typeahead,
		NullSpace: *nullSpace, DisableTN3270E: *classic, TerminalType: *terminalType}
	if strings.Contains(*lu, ",") {
		cfg.LUName = ""
		cfg.LUNames = strings.Split(*lu, ",")
	}
	cfg.CodePage = map[string]*charmap.Charmap{
		"037": charmap.CodePage037, "1047": charmap.CodePage1047, "1140": charmap.CodePage1140,
	}[*codepage]
	if cfg.CodePage == nil {
		switch *codepage {
		case "930", "933", "935", "937", "939":
			cfg.CCSID, _ = strconv.Atoi(*codepage)
		default:
			return fmt.Errorf("unknown code page %q", *codepage)
		}
	}
	if *useTLS {
		// Default minimum is TLS 1.2; old OS versions may opt down to 1.0/1.1,
		// or testing can lock to 1.3 only. Certificates are still verified,
		// so self-signed certs are rejected at any version.
		minVersion := uint16(tls.VersionTLS12)
		switch *tlsMinVersion {
		case "", "1.2":
			minVersion = uint16(tls.VersionTLS12)
		case "1.1":
			minVersion = uint16(tls.VersionTLS11)
		case "1.0":
			minVersion = uint16(tls.VersionTLS10)
		case "1.3":
			minVersion = uint16(tls.VersionTLS13)
		default:
			return fmt.Errorf("invalid -tls-min-version %q: must be 1.0, 1.1, 1.2 or 1.3", *tlsMinVersion)
		}
		cfg.TLS = &tls.Config{MinVersion: minVersion}
	}

	var printOutput *os.File
	if *printFile != "" {
		f, err := os.OpenFile(*printFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		printOutput = f
		writer := bufio.NewWriter(f)
		defer func() { err = errors.Join(err, writer.Flush(), f.Sync(), f.Close()) }()
		cfg.Printer = &kalium3270.PrinterConfig{Output: writer, Associate: *associate, EndJob: f.Sync}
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
	if printOutput != nil {
		go func() {
			select {
			case <-stop.Done():
				s.Close()
			case <-s.Done():
			}
		}()
		<-s.Done()
		if errors.Is(s.Err(), kalium3270.ErrPrinterOutput) {
			return s.Err()
		}
		if errors.Is(s.Err(), io.ErrUnexpectedEOF) {
			return s.Err()
		}
		if err := s.Err(); !errors.Is(err, kalium3270.ErrClosed) && !errors.Is(err, io.EOF) {
			return err
		}
		return nil
	}

	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	state, err := term.MakeRaw(in)
	if err != nil {
		return fmt.Errorf("stdin is not a terminal: %w", err)
	}
	defer term.Restore(in, state)

	cols, rows, _ := term.GetSize(out)
	t := vt.New(s, uint16(rows), uint16(cols))
	if *get != "" || *put != "" {
		var running atomic.Bool
		t.SetTransferHandler(func() {
			if !running.CompareAndSwap(false, true) {
				return
			}
			go func() {
				defer running.Store(false)
				if err := transferFile(stop, s, *get, *put, *localFile, *hostType, *text); err != nil {
					fmt.Fprintf(os.Stderr, "\r\nTransfer: %v\r\n", err)
				}
			}()
		})
	}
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
