// Command makefat joins single-architecture Mach-O binaries into one universal
// ("fat") binary, so the macOS companion is a single download that runs on both
// Intel and Apple Silicon. It does what `lipo -create` does, without needing a
// macOS build host.
//
//	go run ./scripts/makefat <output> <input>...
package main

import (
	"debug/macho"
	"encoding/binary"
	"fmt"
	"os"
)

const (
	fatMagic = 0xcafebabe
	// alignBits is the slice alignment as a power of two. 2^14 (16 KiB) is the
	// arm64 page size and is what lipo uses for both amd64 and arm64 slices.
	alignBits = 14
)

type slice struct {
	cpu, subCPU uint32
	data        []byte
}

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: makefat <output> <input> <input>...")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "makefat:", err)
		os.Exit(1)
	}
}

func run(output string, inputs []string) error {
	var slices []slice
	seen := map[uint32]string{}
	for _, in := range inputs {
		data, err := os.ReadFile(in)
		if err != nil {
			return err
		}
		f, err := macho.Open(in)
		if err != nil {
			return fmt.Errorf("%s: not a thin Mach-O binary: %w", in, err)
		}
		cpu, sub := uint32(f.Cpu), f.SubCpu
		f.Close()
		if prev, dup := seen[cpu]; dup {
			return fmt.Errorf("%s and %s are for the same architecture", prev, in)
		}
		seen[cpu] = in
		slices = append(slices, slice{cpu: cpu, subCPU: sub, data: data})
	}

	// Header: magic + count, then one 20-byte fat_arch record per slice. All
	// fields are big-endian regardless of the slices' own byte order.
	const align = 1 << alignBits
	offset := uint32(8 + 20*len(slices))
	header := make([]byte, 0, offset)
	header = binary.BigEndian.AppendUint32(header, fatMagic)
	header = binary.BigEndian.AppendUint32(header, uint32(len(slices)))
	offsets := make([]uint32, len(slices))
	for i, s := range slices {
		offset = (offset + align - 1) &^ (align - 1)
		offsets[i] = offset
		for _, v := range []uint32{s.cpu, s.subCPU, offset, uint32(len(s.data)), alignBits} {
			header = binary.BigEndian.AppendUint32(header, v)
		}
		offset += uint32(len(s.data))
	}

	out, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := out.Write(header); err != nil {
		out.Close()
		return err
	}
	for i, s := range slices {
		if _, err := out.WriteAt(s.data, int64(offsets[i])); err != nil {
			out.Close()
			return err
		}
	}
	return out.Close()
}
