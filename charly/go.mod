module github.com/opencharly/charly/charly

go 1.27.5

require (
	cuelang.org/go v0.18.0
	github.com/alecthomas/kong v1.17.0
	github.com/hashicorp/go-hclog v1.6.3
	github.com/hashicorp/go-plugin v1.8.0
	github.com/opencharly/plugin-addr/candy/plugin-addr v0.2026341.1846
	github.com/opencharly/plugin-agent-pi/candy/plugin-agent-pi v0.2026341.1341
	github.com/opencharly/plugin-agent/candy/plugin-agent v0.2026341.1442
	github.com/opencharly/plugin-agentteams/candy/plugin-agentteams v0.2026341.1738
	github.com/opencharly/plugin-alias/candy/plugin-alias v0.2026341.1724
	github.com/opencharly/plugin-authoring/candy/plugin-authoring v0.2026341.1558
	github.com/opencharly/plugin-box/candy/plugin-box v0.2026348.427
	github.com/opencharly/plugin-build/candy/plugin-build v0.2026348.1230
	github.com/opencharly/plugin-builder/candy/plugin-builder v0.2026341.1746
	github.com/opencharly/plugin-cache/candy/plugin-cache v0.2026348.1007
	github.com/opencharly/plugin-candy-kind/candy/plugin-candy-kind v0.2026346.1534
	github.com/opencharly/plugin-candy/candy/plugin-candy v0.2026343.2159
	github.com/opencharly/plugin-check/candy/plugin-check v0.2026341.1601
	github.com/opencharly/plugin-clean/candy/plugin-clean v0.2026348.1117
	github.com/opencharly/plugin-cmd/candy/plugin-cmd v0.2026346.1522
	github.com/opencharly/plugin-command/candy/plugin-command v0.2026341.1420
	github.com/opencharly/plugin-distro/candy/plugin-distro v0.2026342.1348
	github.com/opencharly/plugin-dns/candy/plugin-dns v0.2026341.1637
	github.com/opencharly/plugin-doctor/candy/plugin-doctor v0.2026341.1449
	github.com/opencharly/plugin-dsh/candy/plugin-dsh v0.2026341.1739
	github.com/opencharly/plugin-egress/candy/plugin-egress v0.2026347.1107
	github.com/opencharly/plugin-enc/candy/plugin-enc v0.2026347.1107
	github.com/opencharly/plugin-example-bootstrap/candy/plugin-example-bootstrap v0.2026341.1244
	github.com/opencharly/plugin-example-command/candy/plugin-example-command v0.2026341.1238
	github.com/opencharly/plugin-example-external/candy/plugin-example-external v0.2026341.1711
	github.com/opencharly/plugin-example/candy/plugin-example v0.2026342.1108
	github.com/opencharly/plugin-examplerunverb/candy/plugin-examplerunverb v0.2026341.1343
	github.com/opencharly/plugin-feature/candy/plugin-feature v0.2026348.1137
	github.com/opencharly/plugin-file/candy/plugin-file v0.2026341.1647
	github.com/opencharly/plugin-fleet/candy/plugin-fleet v0.2026348.1126
	github.com/opencharly/plugin-gpu/candy/plugin-gpu v0.2026341.1840
	github.com/opencharly/plugin-harness-kind/candy/plugin-harness-kind v0.2026341.1753
	github.com/opencharly/plugin-http/candy/plugin-http v0.2026341.1707
	github.com/opencharly/plugin-init/candy/plugin-init v0.2026350.1002
	github.com/opencharly/plugin-installstep/candy/plugin-installstep v0.2026347.1054
	github.com/opencharly/plugin-interface/candy/plugin-interface v0.2026341.1656
	github.com/opencharly/plugin-k8sgen/candy/plugin-k8sgen v0.2026347.1107
	github.com/opencharly/plugin-kernel-param/candy/plugin-kernel-param v0.2026341.1657
	github.com/opencharly/plugin-loader/candy/plugin-loader v0.2026348.1137
	github.com/opencharly/plugin-matching/candy/plugin-matching v0.2026341.1631
	github.com/opencharly/plugin-migrate/candy/plugin-migrate v0.2026348.516
	github.com/opencharly/plugin-mount/candy/plugin-mount v0.2026341.1251
	github.com/opencharly/plugin-oci/candy/plugin-oci v0.2026341.1817
	github.com/opencharly/plugin-ollama/candy/plugin-ollama v0.2026341.1355
	github.com/opencharly/plugin-package/candy/plugin-package v0.2026341.1656
	github.com/opencharly/plugin-pod/candy/plugin-pod v0.2026348.1115
	github.com/opencharly/plugin-port/candy/plugin-port v0.2026341.1620
	github.com/opencharly/plugin-preempt/candy/plugin-preempt v0.2026341.1425
	github.com/opencharly/plugin-process/candy/plugin-process v0.2026341.1703
	github.com/opencharly/plugin-refs/candy/plugin-refs v0.2026341.1308
	github.com/opencharly/plugin-resource/candy/plugin-resource v0.2026341.1746
	github.com/opencharly/plugin-service/candy/plugin-service v0.2026341.1711
	github.com/opencharly/plugin-settings/candy/plugin-settings v0.2026341.1609
	github.com/opencharly/plugin-sidecar/candy/plugin-sidecar v0.2026341.1747
	github.com/opencharly/plugin-ssh/candy/plugin-ssh v0.2026341.1312
	github.com/opencharly/plugin-status/candy/plugin-status v0.2026347.1125
	github.com/opencharly/plugin-substrate/candy/plugin-substrate v0.2026348.1058
	github.com/opencharly/plugin-task/candy/plugin-task v0.2026345.1330
	github.com/opencharly/plugin-tmux/candy/plugin-tmux v0.2026348.959
	github.com/opencharly/plugin-tunnel/candy/plugin-tunnel v0.2026348.1023
	github.com/opencharly/plugin-unix-group/candy/plugin-unix-group v0.2026348.1023
	github.com/opencharly/plugin-user/candy/plugin-user v0.2026341.1637
	github.com/opencharly/plugin-vm/candy/plugin-vm v0.2026348.137
	github.com/opencharly/sdk v0.2026350.1229
	github.com/opencharly/spec v0.2026350.1424
	golang.org/x/term v0.49.0
	google.golang.org/grpc v1.86.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	cuelabs.dev/go/oci/ociregistry v0.0.0-20261026160121-545c0455168d // indirect
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/charmbracelet/colorprofile v0.4.2 // indirect
	github.com/charmbracelet/ultraviolet v0.0.0-20260303162955-0b88c25f3fff // indirect
	github.com/charmbracelet/x/ansi v0.11.7 // indirect
	github.com/charmbracelet/x/exp/ordered v0.1.0 // indirect
	github.com/charmbracelet/x/term v0.2.2 // indirect
	github.com/charmbracelet/x/termios v0.1.1 // indirect
	github.com/charmbracelet/x/vt v0.0.0-20260615092313-b57e5e6d29bb // indirect
	github.com/charmbracelet/x/windows v0.2.2 // indirect
	github.com/clipperhouse/displaywidth v0.11.0 // indirect
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/cockroachdb/apd/v3 v3.2.4-0.20261022180432-e9c7a71a8579 // indirect
	github.com/containerd/containerd/v2 v2.4.1 // indirect
	github.com/containerd/errdefs v1.0.0 // indirect
	github.com/containerd/log v0.2.0 // indirect
	github.com/containerd/stargz-snapshotter/estargz v0.18.1 // indirect
	github.com/digitalocean/go-libvirt v0.0.0-20260217163227-273eaa321819 // indirect
	github.com/docker/cli v29.0.3+incompatible // indirect
	github.com/docker/distribution v2.8.3+incompatible // indirect
	github.com/docker/docker-credential-helpers v0.9.3 // indirect
	github.com/emicklei/proto v1.14.3 // indirect
	github.com/expr-lang/expr v1.17.8 // indirect
	github.com/fatih/color v1.19.0 // indirect
	github.com/fsnotify/fsnotify v1.10.1 // indirect
	github.com/goccy/go-yaml v1.19.3-0.20260407131736-edee2f91616c // indirect
	github.com/golang/protobuf v1.5.4 // indirect
	github.com/google/go-containerregistry v0.20.7 // indirect
	github.com/google/renameio/v2 v2.0.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/yamux v0.1.2 // indirect
	github.com/kata-containers/govmm v0.0.0-20220119175834-88960a15dacd // indirect
	github.com/klauspost/compress v1.20.0 // indirect
	github.com/lucasb-eyer/go-colorful v1.4.0 // indirect
	github.com/mailru/easyjson v0.7.7 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mattn/go-runewidth v0.0.23 // indirect
	github.com/mitchellh/go-homedir v1.1.0 // indirect
	github.com/mitchellh/go-wordwrap v1.0.1 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/oklog/run v1.2.0 // indirect
	github.com/ollama/ollama v0.40.5 // indirect
	github.com/opencontainers/go-digest v1.0.1-0.20261015205711-63db54280247 // indirect
	github.com/opencontainers/image-spec v1.1.1 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/protocolbuffers/txtpbfmt v0.0.0-20261204212908-c14cacc311d3 // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	github.com/robfig/cron/v3 v3.0.1 // indirect
	github.com/rogpeppe/go-internal v1.16.1-0.20261005065351-38c169d642f5 // indirect
	github.com/sirupsen/logrus v1.10.2 // indirect
	github.com/tidwall/gjson v1.19.0 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/vbatts/tar-split v0.12.2 // indirect
	github.com/wk8/go-ordered-map/v2 v2.1.8 // indirect
	github.com/xo/terminfo v0.0.0-20220910002029-abceb7e1c41e // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	go.yaml.in/yaml/v4 v4.0.0 // indirect
	golang.org/x/crypto v0.61.0 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	libvirt.org/go/libvirtxml v1.12005.0 // indirect
)
