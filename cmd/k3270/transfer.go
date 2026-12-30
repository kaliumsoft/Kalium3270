package main

import (
	"context"
	"errors"
	"os"

	kalium3270 "github.com/kaliumsoft/Kalium3270"
)

func transferFile(ctx context.Context, s *kalium3270.Session, get, put, path, host string, text bool) (err error) {
	cfg := kalium3270.TransferConfig{Host: host, Text: text}
	var f *os.File
	if get != "" {
		cfg.HostFile = get
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		cfg.Destination = f
	} else {
		cfg.HostFile = put
		f, err = os.Open(path)
		cfg.Source = f
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	x, err := s.StartTransfer(ctx, cfg)
	if err != nil {
		return err
	}
	if err := x.Wait(); err != nil {
		return err
	}
	if get != "" {
		return f.Sync()
	}
	return nil
}
