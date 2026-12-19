package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"strings"
	"testing"
)

type fakeDaisy struct {
	serial, version, fault string
	generation             int
	writes                 []string
}

func (f *fakeDaisy) Run(ctx context.Context, tool string, args ...string) ([]byte, []byte, error) {
	if tool != "fastboot" {
		panic(tool)
	}
	if args[0] == "devices" {
		v := f.serial + " fastboot\n"
		if f.fault == "multiple" {
			v += "second fastboot\n"
		}
		return []byte(v), nil, nil
	}
	if args[0] != "-s" || args[1] != f.serial {
		panic("not targeting selected serial")
	}
	switch args[2] {
	case "getvar":
		key := args[3]
		v := map[string]string{"product": "MinKernel", "minkernel-version": f.version, "version-bootloader": f.version, "minkernel-device": "daisy", "partition-size:minkernel": "0x00800000"}[key]
		if f.fault == key {
			v = "no"
		}
		return nil, []byte(key + ": " + v + "\nFinished. Total time: 0.02s\n"), nil
	case "reboot":
		f.generation++
		if len(args) != 3 {
			panic("unexpected reboot target")
		}
		if f.fault != "old version" {
			f.version = "0.0.23"
		}
	case "flash":
		f.writes = append(f.writes, args[3])
		if f.fault == "write" {
			return nil, []byte("FAILED (remote: readback mismatch)"), nil
		}
	default:
		panic(strings.Join(args, " "))
	}
	return nil, nil, nil
}

func TestDaisyUpdate(t *testing.T) {
	for _, tt := range []struct{ version, fault, write string }{
		{"", "missing version", ""}, {"0.0.22", "", "minkernel"}, {"0.0.22", "product", ""},
		{"0.0.22", "minkernel-device", ""}, {"0.0.22", "partition-size:minkernel", ""}, {"0.0.22", "multiple", ""},
		{"0.0.22", "write", "minkernel"}, {"0.0.22", "old version", "minkernel"}, {"0.0.22", "minkernel-version", ""},
	} {
		f := &fakeDaisy{serial: "MinKernel-msm8953", version: tt.version, fault: tt.fault}
		d := daisyUpdater{f, func(string) (usbLocation, error) { return usbLocation{"1-9", fmt.Sprint(f.generation)}, nil }, func(string, int, string) {}}
		err := d.run(context.Background(), f.serial, "/image", tt.version, "0.0.23")
		if (err == nil) != (tt.fault == "") || strings.Join(f.writes, ",") != tt.write || tt.fault == "write" && f.generation != 0 {
			t.Fatalf("%+v: %v %v", tt, f, err)
		}
	}
}

func TestDaisyImage(t *testing.T) {
	b := make([]byte, 6144)
	copy(b, "ANDROID!")
	for off, v := range map[int]uint32{8: 1024, 12: 0x80008000, 16: 1, 36: 2048, 2092: 256, 2304: 0xedfe0dd0} {
		binary.LittleEndian.PutUint32(b[off:], v)
	}
	copy(b[2104:], "ARM\x64")
	copy(b[2112:], "MKDSYv1:0.0.22")
	binary.LittleEndian.PutUint32(b[2044:], crc32.ChecksumIEEE(b))
	if p := os.Getenv("DAISY_TEST_IMAGE"); p != "" {
		var err error
		b, err = os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(v string) error { return validateDaisyUpdate(b, v, fmt.Sprintf("%x", sha256.Sum256(b))) }
	if err := check("0.0.22"); err != nil {
		t.Fatal(err)
	}
	if check("0.0.23") == nil {
		t.Fatal("accepted wrong version")
	}
	b[len(b)-1] ^= 1
	if check("0.0.22") == nil {
		t.Fatal("accepted corrupted data")
	}
}
