module github.com/MongooseMoo/barn

go 1.27.4

require (
	github.com/beorn7/perks v1.0.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/coreos/go-semver v0.3.1 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/btree v1.1.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/munnerz/goautoneg v0.0.0-20191010083416-a7dc8b61c822 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/prometheus/client_model v0.6.2 // indirect
	github.com/prometheus/common v0.66.1 // indirect
	github.com/prometheus/procfs v0.16.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/soypat/lneto v0.4.0 // indirect
	go.yaml.in/yaml/v2 v2.4.2 // indirect
	golang.org/x/exp v0.0.0-20250711185948-6ae5c78190dc // indirect
	golang.org/x/time v0.15.0 // indirect
	google.golang.org/protobuf v1.36.11 // indirect
	gvisor.dev/gvisor v0.0.0-20261123062844-83df8eae069e // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

require (
	github.com/MongooseMoo/turnover v0.0.0
	github.com/coder/websocket v1.8.14
	github.com/digitive/crypt v0.2.0
	github.com/dlclark/regexp2 v1.12.0
	github.com/go-crypt/x v0.4.12
	github.com/go-regexp/pcre2 v0.1.0
	github.com/google/pprof v0.0.0-20261016150608-1facf8f91b50
	github.com/prometheus/client_golang v1.23.2
	github.com/rivo/uniseg v0.4.7
	github.com/samyfodil/wazy v0.8.0
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.0.9
	github.com/tetratelabs/wazero v1.12.0
	github.com/usbarmory/go-net v0.0.0-20261214131125-ec57ac5b2ddb
	github.com/usbarmory/tamago v1.27.5
	go.bytecodealliance.org v0.7.0
	golang.org/x/crypto v0.57.0
	golang.org/x/sys v0.49.0
	golang.org/x/text v0.42.0
	modernc.org/libc v1.80.1
	modernc.org/sqlite v1.63.0
	pgregory.net/rapid v1.3.0
)

replace github.com/samyfodil/wazy => github.com/MongooseMoo/wazy v0.8.1-0.20261121051357-b3b0e893902e

replace github.com/usbarmory/go-net => github.com/ctoth/go-net v0.0.0-20261219070310-8627bbece448

replace github.com/MongooseMoo/turnover => ../turnover
