package installer

import "testing"

// looksLikePartition decides whether a node gets repartitioned or mkfs'd, so a
// wrong answer here destroys data the user never agreed to lose. The nvme /
// mmcblk cases are the subtle ones: their DISK names already end in digits, so
// "trailing digit means partition" would misclassify /dev/nvme0n1 as a
// partition and let PartMode=partition run mkfs.ext4 over a whole disk.
func TestLooksLikePartition(t *testing.T) {
	cases := []struct {
		node string
		want bool
	}{
		// whole disks
		{"/dev/sda", false},
		{"/dev/vdb", false},
		{"/dev/hda", false},
		{"/dev/nvme0n1", false},
		{"/dev/mmcblk0", false},
		{"/dev/loop0", false},
		// partitions
		{"/dev/sda1", true},
		{"/dev/sda15", true},
		{"/dev/vdb3", true},
		{"/dev/nvme0n1p2", true},
		{"/dev/mmcblk0p1", true},
		{"/dev/loop0p2", true},
		// not devices at all
		{"", false},
		{"sda1", false},
		{"/dev/", false},
	}
	for _, c := range cases {
		if got := looksLikePartition(c.node); got != c.want {
			t.Errorf("looksLikePartition(%q) = %v, want %v", c.node, got, c.want)
		}
	}
}

// The two PartMode values take opposite kinds of node. Mixing them up is the
// destructive mistake: erase on a partition would blow away the whole disk's
// table, and partition on a disk would mkfs over that table.
func TestValidateRejectsMismatchedPartModeAndNode(t *testing.T) {
	base := func() Config {
		return Config{
			User:     UserSpec{Username: "pavo", Password: "hunter2"},
			Hostname: "peacock",
			Locale:   "en_US.UTF-8",
			Keymap:   "us",
			Timezone: "Europe/Istanbul",
		}
	}

	t.Run("erase rejects a partition node", func(t *testing.T) {
		c := base()
		c.TargetDiskNode = "/dev/sda3"
		c.PartMode = "erase"
		if err := c.Validate(); err == nil {
			t.Fatal("expected erase+partition to be rejected; it would destroy the whole disk")
		}
	})

	t.Run("partition rejects a whole-disk node", func(t *testing.T) {
		c := base()
		c.TargetDiskNode = "/dev/sda"
		c.PartMode = "partition"
		if err := c.Validate(); err == nil {
			t.Fatal("expected partition+disk to be rejected; it would mkfs over the partition table")
		}
	})

	t.Run("erase accepts a whole disk", func(t *testing.T) {
		c := base()
		c.TargetDiskNode = "/dev/sda"
		c.PartMode = "erase"
		if err := c.Validate(); err != nil {
			t.Fatalf("erase on a whole disk should be valid, got %v", err)
		}
	})

	t.Run("partition accepts an existing partition", func(t *testing.T) {
		c := base()
		c.TargetDiskNode = "/dev/nvme0n1p3"
		c.PartMode = "partition"
		if err := c.Validate(); err != nil {
			t.Fatalf("partition on a partition should be valid, got %v", err)
		}
	})

	t.Run("manual is still refused", func(t *testing.T) {
		c := base()
		c.TargetDiskNode = "/dev/sda"
		c.PartMode = "manual"
		if err := c.Validate(); err == nil {
			t.Fatal("manual is not implemented and must not be accepted")
		}
	})
}
