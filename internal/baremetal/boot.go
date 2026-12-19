//go:build tamago

// Package baremetal starts Barn on TamaGo's QEMU microvm board. QEMU passes the
// command line (-append) and input files (-fw_cfg name=opt/barn/<path>,file=...)
// through its fw_cfg device; Boot copies each such file to /<path> in TamaGo's
// in-memory file system and brings up the network.
package baremetal

import (
	"log/slog"
	"os"
	"path"
	"strings"
	"time"
)

// fileNamePrefix marks the fw_cfg files Boot copies into the file system.
const fileNamePrefix = "opt/barn/"

// Network defaults match QEMU user networking (-netdev user): the guest is
// 10.0.2.15/24 behind the gateway 10.0.2.2.
const (
	defaultAddress = "10.0.2.15/24"
	defaultGateway = "10.0.2.2"
)

// Boot reads QEMU's boot inputs and returns Barn's command-line arguments.
// The command line's ip=<CIDR> and gw=<address> words configure the network
// and every other word is an argument, in order.
func Boot() []string {
	if source, err := setWallClock(); err != nil {
		slog.Warn("bare-metal boot: wall clock not set", slog.String("err", err.Error()))
	} else {
		slog.Info("bare-metal boot: wall clock", slog.String("source", source), slog.Time("now", time.Now()))
	}
	if !fwCfgPresent() {
		slog.Warn("bare-metal boot: no QEMU fw_cfg device, starting without arguments or input files")
		return nil
	}
	address, gateway := defaultAddress, defaultGateway
	var args []string
	for _, word := range strings.Fields(fwCfgCmdline()) {
		switch {
		case strings.HasPrefix(word, "ip="):
			address = strings.TrimPrefix(word, "ip=")
		case strings.HasPrefix(word, "gw="):
			gateway = strings.TrimPrefix(word, "gw=")
		default:
			args = append(args, word)
		}
	}

	dma := fwCfgFeatures()&fwCfgFeatureDMA != 0
	for _, file := range fwCfgFiles() {
		name, ok := strings.CutPrefix(file.name, fileNamePrefix)
		if !ok || name == "" {
			continue
		}
		target := path.Join("/", name)
		data, err := fwCfgRead(file, dma)
		if err == nil {
			err = os.MkdirAll(path.Dir(target), 0o755)
		}
		if err == nil {
			err = os.WriteFile(target, data, 0o600)
		}
		if err != nil {
			slog.Error("bare-metal boot: input file not copied", slog.String("path", target), slog.String("err", err.Error()))
			continue
		}
		slog.Info("bare-metal boot: input file", slog.String("path", target), slog.Int("bytes", len(data)))
	}

	mac, err := startNetwork(address, gateway)
	if err != nil {
		slog.Warn("bare-metal boot: no network", slog.String("err", err.Error()))
	} else {
		slog.Info("bare-metal boot: network", slog.String("address", address), slog.String("gateway", gateway), slog.String("mac", mac))
	}
	return args
}
