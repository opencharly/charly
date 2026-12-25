package schema

import "github.com/opencharly/spec/schema"

// #Os — an operating system a source holds. It fixes the package manager, both inits and every conversion of
// a build (D-SRC-2, D-CANDY-3).
#Os: {
	description!:     schema.#Text
	family!:          schema.#Name // what a candy writes under `os_override:` for this name applies to every os of the family
	version?:         schema.#Text // the release of the system
	package_manager!: schema.#PackageManager
	init!:            #OsInit
	boot?:            #Boot
	inherit?: [...schema.#Name] // the os words whose vocabulary this one extends
	inherit_package?: [...schema.#Package] // the packages every build of this os gets
	bootstrap?:  #OsBootstrap
	workaround?: schema.#Text // a known defect of this os, and what the build does about it
	format?: {[schema.#PackageManager]: #OsFormat}
	base_user?:    schema.#Name // the account an image of this os adopts
	bootstrapper?: #OsBootstrapper
	bootloader?:   schema.#Name // the bootloader an installer of this os writes
	disk_layout?:  #OsDiskLayout
	installer?:    #OsInstaller
}

// #OsInit — the init that runs a service in a container, and the one that runs it on a booted system.
#OsInit: {for r, _ in _initRole {(r)!: schema.#Ref @ref(init)}}
_initRole: {container: {}, system: {}} @vocab(os)

// #Boot — the firmware a disk of this os boots under.
#Boot: {firmware: *"uefi" | or(_firmwareWord)}
_firmware: {uefi: {}, bios: {}, uefi_secure: {}} @vocab(os)
_firmwareWord: [for w, _ in _firmware {w}]

// #OsBootstrap — the command that fills a root filesystem, what it installs, and what it keeps between runs.
#OsBootstrap: {install?: schema.#Text, package?: [...schema.#Package], cache_mount?: [...schema.#AbsPath]}

// #OsFormat — the rules a rendered service unit has to pass, and the packages only this os can supply.
#OsFormat: {validate?: [...schema.#Text], local_package?: [...schema.#Package]}

// #OsBootstrapper — the tool that makes this os from nothing, by the family that has it.
#OsBootstrapper: {pacstrap?: schema.#Text, debootstrap?: schema.#Text}

// #OsDiskLayout — the partitions an installer of this os creates.
#OsDiskLayout: {efi?: schema.#AbsPath, root?: schema.#AbsPath, swap?: schema.#AbsPath}

// #OsInstaller — the answer file an unattended install reads, and the volume it is served on.
#OsInstaller: {answer?: schema.#AbsPath, volume?: schema.#Name}
