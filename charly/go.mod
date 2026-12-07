module github.com/opencharly/charly/charly

go 1.26.8

require (
	cuelang.org/go v0.16.1
	github.com/alecthomas/kong v1.15.0
	github.com/hashicorp/go-plugin v1.8.0
	github.com/opencharly/plugin-addr/candy/plugin-addr v0.2026341.1611
	github.com/opencharly/plugin-agent-pi/candy/plugin-agent-pi v0.2026341.1341
	github.com/opencharly/plugin-agent/candy/plugin-agent v0.2026341.1442
	github.com/opencharly/plugin-agentteams/candy/plugin-agentteams v0.2026338.925
	github.com/opencharly/plugin-alias/candy/plugin-alias v0.2026341.1214
	github.com/opencharly/plugin-authoring/candy/plugin-authoring v0.2026341.1558
	github.com/opencharly/plugin-box/candy/plugin-box v0.2026341.1413
	github.com/opencharly/plugin-build/candy/plugin-build v0.2026341.1228
	github.com/opencharly/plugin-builder/candy/plugin-builder v0.2026341.1224
	github.com/opencharly/plugin-cache/candy/plugin-cache v0.2026341.1419
	github.com/opencharly/plugin-candy-kind/candy/plugin-candy-kind v0.2026341.1557
	github.com/opencharly/plugin-candy/candy/plugin-candy v0.2026341.1235
	github.com/opencharly/plugin-check/candy/plugin-check v0.2026341.1601
	github.com/opencharly/plugin-clean/candy/plugin-clean v0.2026341.1243
	github.com/opencharly/plugin-cmd/candy/plugin-cmd v0.2026341.1238
	github.com/opencharly/plugin-command/candy/plugin-command v0.2026341.1420
	github.com/opencharly/plugin-distro/candy/plugin-distro v0.2026341.1205-0.20261207152124-6995bcd6983b
	github.com/opencharly/plugin-dns/candy/plugin-dns v0.2026341.1353
	github.com/opencharly/plugin-doctor/candy/plugin-doctor v0.2026341.1449
	github.com/opencharly/plugin-dsh/candy/plugin-dsh v0.2026338.1125
	github.com/opencharly/plugin-egress/candy/plugin-egress v0.2026341.1344
	github.com/opencharly/plugin-enc/candy/plugin-enc v0.2026341.1224
	github.com/opencharly/plugin-example-bootstrap/candy/plugin-example-bootstrap v0.2026341.1244
	github.com/opencharly/plugin-example-command/candy/plugin-example-command v0.2026341.1238
	github.com/opencharly/plugin-example-external/candy/plugin-example-external v0.2026341.1238
	github.com/opencharly/plugin-example/candy/plugin-example v0.2026341.1348
	github.com/opencharly/plugin-examplerunverb/candy/plugin-examplerunverb v0.2026341.1343
	github.com/opencharly/plugin-feature/candy/plugin-feature v0.2026341.1247
	github.com/opencharly/plugin-file/candy/plugin-file v0.2026341.1345
	github.com/opencharly/plugin-fleet/candy/plugin-fleet v0.2026341.1246
	github.com/opencharly/plugin-gpu/candy/plugin-gpu v0.2026341.1418
	github.com/opencharly/plugin-harness-kind/candy/plugin-harness-kind v0.2026341.1247
	github.com/opencharly/plugin-http/candy/plugin-http v0.2026341.1247
	github.com/opencharly/plugin-init/candy/plugin-init v0.2026341.1247
	github.com/opencharly/plugin-installstep/candy/plugin-installstep v0.2026341.1220
	github.com/opencharly/plugin-interface/candy/plugin-interface v0.2026341.1255
	github.com/opencharly/plugin-k8sgen/candy/plugin-k8sgen v0.2026341.1251
	github.com/opencharly/plugin-kernel-param/candy/plugin-kernel-param v0.2026341.1252
	github.com/opencharly/plugin-loader/candy/plugin-loader v0.2026341.1611
	github.com/opencharly/plugin-matching/candy/plugin-matching v0.2026341.1631
	github.com/opencharly/plugin-migrate/candy/plugin-migrate v0.2026341.1424
	github.com/opencharly/plugin-mount/candy/plugin-mount v0.2026341.1251
	github.com/opencharly/plugin-oci/candy/plugin-oci v0.2026341.1437
	github.com/opencharly/plugin-ollama/candy/plugin-ollama v0.2026341.1355
	github.com/opencharly/plugin-package/candy/plugin-package v0.2026341.1414
	github.com/opencharly/plugin-pod/candy/plugin-pod v0.2026341.1424
	github.com/opencharly/plugin-port/candy/plugin-port v0.2026341.1620
	github.com/opencharly/plugin-preempt/candy/plugin-preempt v0.2026341.1425
	github.com/opencharly/plugin-process/candy/plugin-process v0.2026341.1300
	github.com/opencharly/plugin-refs/candy/plugin-refs v0.2026341.1308
	github.com/opencharly/plugin-resource/candy/plugin-resource v0.2026341.1307
	github.com/opencharly/plugin-service/candy/plugin-service v0.2026341.1308
	github.com/opencharly/plugin-settings/candy/plugin-settings v0.2026341.1609
	github.com/opencharly/plugin-sidecar/candy/plugin-sidecar v0.2026341.1302
	github.com/opencharly/plugin-ssh/candy/plugin-ssh v0.2026341.1312
	github.com/opencharly/plugin-status/candy/plugin-status v0.2026341.1404
	github.com/opencharly/plugin-substrate/candy/plugin-substrate v0.2026341.1431
	github.com/opencharly/plugin-tmux/candy/plugin-tmux v0.2026341.1415
	github.com/opencharly/plugin-tunnel/candy/plugin-tunnel v0.2026341.1314
	github.com/opencharly/plugin-unix-group/candy/plugin-unix-group v0.2026341.1408
	github.com/opencharly/plugin-user/candy/plugin-user v0.2026341.1330
	github.com/opencharly/plugin-vm/candy/plugin-vm v0.2026341.1434
	github.com/opencharly/sdk v0.2026341.1655
	golang.org/x/term v0.45.0
	google.golang.org/grpc v1.83.2
	gopkg.in/yaml.v3 v3.0.1
)

require (
	cuelabs.dev/go/oci/ociregistry v0.0.0-20251212221603-3adeb8663819 // indirect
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
	github.com/containerd/containerd/v2 v2.4.1 // indirect
	github.com/containerd/errdefs v1.0.0 // indirect
	github.com/containerd/log v0.2.0 // indirect
	github.com/containerd/stargz-snapshotter/estargz v0.18.1 // indirect
	github.com/digitalocean/go-libvirt v0.0.0-20260217163227-273eaa321819 // indirect
	github.com/docker/cli v29.0.3+incompatible // indirect
	github.com/docker/distribution v2.8.3+incompatible // indirect
	github.com/docker/docker-credential-helpers v0.9.3 // indirect
	github.com/expr-lang/expr v1.17.8 // indirect
	github.com/fsnotify/fsnotify v1.10.1 // indirect
	github.com/google/go-containerregistry v0.20.7 // indirect
	github.com/google/renameio/v2 v2.0.2 // indirect
	github.com/kata-containers/govmm v0.0.0-20220119175834-88960a15dacd // indirect
	github.com/klauspost/compress v1.20.0 // indirect
	github.com/lucasb-eyer/go-colorful v1.4.0 // indirect
	github.com/mailru/easyjson v0.7.7 // indirect
	github.com/mattn/go-runewidth v0.0.23 // indirect
	github.com/mitchellh/go-homedir v1.1.0 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/ollama/ollama v0.40.5 // indirect
	github.com/opencontainers/go-digest v1.0.0 // indirect
	github.com/opencontainers/image-spec v1.1.1 // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	github.com/robfig/cron/v3 v3.0.1 // indirect
	github.com/rogpeppe/go-internal v1.14.1 // indirect
	github.com/sirupsen/logrus v1.10.2 // indirect
	github.com/tidwall/gjson v1.19.0 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/vbatts/tar-split v0.12.2 // indirect
	github.com/wk8/go-ordered-map/v2 v2.1.8 // indirect
	github.com/xo/terminfo v0.0.0-20220910002029-abceb7e1c41e // indirect
	golang.org/x/crypto v0.56.0 // indirect
	golang.org/x/mod v0.41.0 // indirect
	golang.org/x/oauth2 v0.36.0 // indirect
	golang.org/x/sync v0.23.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	libvirt.org/go/libvirtxml v1.12005.0 // indirect
)

require (
	github.com/cockroachdb/apd/v3 v3.2.1 // indirect
	github.com/emicklei/proto v1.14.3 // indirect
	github.com/fatih/color v1.15.0 // indirect
	github.com/golang/protobuf v1.5.4 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/go-hclog v1.6.3
	github.com/hashicorp/yamux v0.1.2 // indirect
	github.com/mattn/go-colorable v0.1.13 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/mitchellh/go-wordwrap v1.0.1 // indirect
	github.com/oklog/run v1.1.0 // indirect
	github.com/opencharly/plugin-task/candy/plugin-task v0.2026340.613-0.20261207113238-3893d60c4d18
	github.com/opencharly/spec v0.2026341.918
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/protocolbuffers/txtpbfmt v0.0.0-20260217160748-a481f6a22f94 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/net v0.58.0 // indirect
	golang.org/x/text v0.42.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260825221802-da73d73af1c5 // indirect
)
