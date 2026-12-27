package devicewatch

import (
	"context"
	"errors"
	"strings"

	"golang.org/x/sys/windows"
)

type portableDeviceProbe struct{}

func NewMTPProbe() MTPProbe { return portableDeviceProbe{} }

// Only inspect present USB devices in the Windows Portable Devices setup
// class. A vendor ID alone can also belong to a bootloader or a peripheral.
func (portableDeviceProbe) Probe(ctx context.Context) (*MTPInfo, error) {
	class := windows.GUID{Data1: 0xeec5ad98, Data2: 0x8080, Data3: 0x425f, Data4: [8]byte{0x92, 0x2a, 0xda, 0xbf, 0x3d, 0xe3, 0xf6, 0x9a}}
	set, err := windows.SetupDiGetClassDevsEx(&class, "USB", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dev, err := set.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		id, err := set.DeviceInstanceID(dev)
		if err != nil {
			continue
		}
		ids, _ := set.DeviceRegistryProperty(dev, windows.SPDRP_COMPATIBLEIDS)
		compatible, _ := ids.([]string)
		info := portableUSBInfo(id, compatible)
		if info == nil {
			continue
		}
		name, _ := set.DeviceRegistryProperty(dev, windows.SPDRP_FRIENDLYNAME)
		info.Product, _ = name.(string)
		info.Product = strings.TrimSpace(info.Product)
		return info, nil
	}
}
