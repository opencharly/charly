package schema

import "github.com/opencharly/spec/schema"

// #DeviceType — the row of the capability type `device` (D-CAP-2). Core leases each device that a
// deployment is granted (D-HW-8).
#DeviceType: {
	key: or(_deviceWord)
	need: {}
	use: {}
	lease: true
}

// _device — each word with the path a Linux host serves it at.
_device: [schema.#Word]: schema.#NativeRow
_device: {
	kvm:       {native: "/dev/kvm"}
	render:    {native: "/dev/dri"}
	fuse:      {native: "/dev/fuse"}
	tun:       {native: "/dev/net/tun"}
	vhost_net: {native: "/dev/vhost-net"}
	vsock:     {native: "/dev/vsock"}
	hwrng:     {native: "/dev/hwrng"}
	kfd:       {native: "/dev/kfd"}
} @vocab(device)
_deviceWord: [for word, _ in _device {word}]
