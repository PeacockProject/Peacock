package adb

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseDevices(t *testing.T) {
	out := []byte(`* daemon not running; starting now at tcp:5037
* daemon started successfully
List of devices attached
R58M123ABC	device usb:1-1 product:beyond1lte model:SM_G973F device:beyond1lte transport_id:1
192.168.1.5:5555	offline transport_id:2
????????????	unauthorized transport_id:3
0123456789	recovery usb:3-2
abcd1234	no permissions (user in plugdev group; are your udev rules wrong?); see [http://developer.android.com/tools/device.html] usb:1-4
`)
	got := ParseDevices(out)
	if len(got) != 5 {
		t.Fatalf("got %d devices, want 5: %+v", len(got), got)
	}
	if got[0].Serial != "R58M123ABC" || got[0].State != "device" || got[0].Product != "beyond1lte" ||
		got[0].Model != "SM G973F" || got[0].Device != "beyond1lte" || got[0].TransportID != "1" || got[0].USB != "1-1" {
		t.Fatalf("device[0] = %+v", got[0])
	}
	if got[1].Serial != "192.168.1.5:5555" || got[1].State != "offline" {
		t.Fatalf("device[1] = %+v", got[1])
	}
	if got[2].Serial != "????????????" || got[2].State != "unauthorized" {
		t.Fatalf("device[2] = %+v", got[2])
	}
	if got[3].Serial != "0123456789" || got[3].State != "recovery" || got[3].USB != "3-2" {
		t.Fatalf("device[3] = %+v", got[3])
	}
	if got[4].Serial != "abcd1234" || got[4].State != "no permissions" || got[4].USB != "1-4" {
		t.Fatalf("device[4] = %+v", got[4])
	}
	auth := DevicesForState(got, "device")
	if len(auth) != 1 || auth[0].Serial != "R58M123ABC" {
		t.Fatalf("DevicesForState(device) = %+v", auth)
	}
}

func TestParseProps(t *testing.T) {
	out := []byte(`[ro.product.manufacturer]: [Xiaomi]
[ro.product.device]: [daisy]
[ro.build.version.release]: [10]
[empty]: []
[no closing bracket
`)
	props := ParseProps(out)
	want := map[string]string{
		"ro.product.manufacturer":  "Xiaomi",
		"ro.product.device":        "daisy",
		"ro.build.version.release": "10",
		"empty":                    "",
	}
	if !reflect.DeepEqual(props, want) {
		t.Fatalf("ParseProps = %#v, want %#v", props, want)
	}
}

func fakeClient(handler func(argv []string) ([]byte, []byte, error)) *Client {
	return &Client{
		Prefix: []string{"adb"},
		Exec: func(ctx context.Context, argv []string) ([]byte, []byte, error) {
			return handler(argv)
		},
	}
}

func TestClientCommands(t *testing.T) {
	var calls [][]string
	c := fakeClient(func(argv []string) ([]byte, []byte, error) {
		calls = append(calls, append([]string(nil), argv...))
		joined := strings.Join(argv, " ")
		switch {
		case strings.HasSuffix(joined, "version"):
			return []byte("Android Debug Bridge version 1.0.41\n"), nil, nil
		case strings.Contains(joined, "getprop ro.product.device"):
			return []byte("daisy\n"), nil, nil
		case strings.HasSuffix(joined, "shell getprop"):
			return []byte("[ro.product.device]: [daisy]\n[ro.boot.hardware]: [qcom]\n"), nil, nil
		case strings.Contains(joined, "exec-out dd"):
			return []byte{0x00, 0x01, 0x02}, nil, nil
		case strings.Contains(joined, "shell getprop ro.fail"):
			return nil, []byte("error: closed"), errors.New("exit status 1")
		}
		return nil, nil, nil
	})
	ctx := context.Background()
	if !c.Available(ctx) {
		t.Fatal("Available = false")
	}
	prop, err := c.GetProp(ctx, "SER", "ro.product.device")
	if err != nil || prop != "daisy" {
		t.Fatalf("GetProp = %q, %v", prop, err)
	}
	props, err := c.Props(ctx, "SER")
	if err != nil || props["ro.boot.hardware"] != "qcom" {
		t.Fatalf("Props = %v, %v", props, err)
	}
	raw, err := c.ExecOut(ctx, "SER", "dd if=/dev/block/recovery bs=4096 count=1")
	if err != nil || len(raw) != 3 {
		t.Fatalf("ExecOut = %v, %v", raw, err)
	}
	if err := c.Reboot(ctx, "SER", "bootloader"); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	if err := c.Push(ctx, "SER", "/tmp/a.img", "/tmp/b.img"); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if _, err := c.GetProp(ctx, "SER", "ro.fail"); err == nil || !strings.Contains(err.Error(), "error: closed") {
		t.Fatalf("GetProp failure = %v", err)
	}

	assertHasCall := func(sub ...string) {
		t.Helper()
		want := append([]string{"adb", "-s", "SER"}, sub...)
		for _, call := range calls {
			if reflect.DeepEqual(call, want) {
				return
			}
		}
		t.Fatalf("missing call %v in %v", want, calls)
	}
	assertHasCall("shell", "getprop", "ro.product.device")
	assertHasCall("exec-out", "dd if=/dev/block/recovery bs=4096 count=1")
	assertHasCall("reboot", "bootloader")
	assertHasCall("push", "/tmp/a.img", "/tmp/b.img")
}

func TestPrepareRunsAndCleansUp(t *testing.T) {
	prepared, cleaned := 0, 0
	c := fakeClient(func(argv []string) ([]byte, []byte, error) { return nil, nil, nil })
	c.Prepare = func() (func(), error) {
		prepared++
		return func() { cleaned++ }, nil
	}
	if _, err := c.Shell(context.Background(), "SER", "echo hi"); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if prepared != 1 || cleaned != 1 {
		t.Fatalf("prepare=%d cleanup=%d", prepared, cleaned)
	}
}

func TestChrootPrefix(t *testing.T) {
	var got []string
	c := NewChroot("/var/chroot", nil)
	c.Exec = func(ctx context.Context, argv []string) ([]byte, []byte, error) {
		got = argv
		return nil, nil, nil
	}
	if err := c.Reboot(context.Background(), "", "recovery"); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	want := []string{"sudo", "chroot", "/var/chroot", "/usr/bin/adb", "reboot", "recovery"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %v, want %v", got, want)
	}
}
