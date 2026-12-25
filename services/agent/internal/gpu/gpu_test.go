package gpu

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseNvidiaSMI(t *testing.T) {
	out := "NVIDIA GeForce RTX 5060, 37, 2048, 8151, 54, 61.25\n" +
		"NVIDIA GeForce RTX 3050 Laptop GPU, [N/A], 512, 4096, [Not Supported], [N/A]\n"
	gpus := ParseNvidiaSMI(out)
	if len(gpus) != 2 {
		t.Fatalf("want 2 gpus, got %d", len(gpus))
	}
	g := gpus[0]
	if g.Name != "NVIDIA GeForce RTX 5060" || g.Vendor != "nvidia" || g.Source != "nvidia-smi" {
		t.Fatalf("identity wrong: %+v", g)
	}
	if g.UtilizationPercent == nil || *g.UtilizationPercent != 37 {
		t.Fatalf("util: %v", g.UtilizationPercent)
	}
	if g.MemoryUsedBytes == nil || *g.MemoryUsedBytes != 2048<<20 || *g.MemoryTotalBytes != 8151<<20 {
		t.Fatalf("memory wrong: %+v", g)
	}
	if *g.TemperatureC != 54 || *g.PowerWatts != 61.25 {
		t.Fatalf("temp/power wrong: %+v", g)
	}
	n := gpus[1]
	if n.UtilizationPercent != nil || n.TemperatureC != nil || n.PowerWatts != nil {
		t.Fatalf("N/A values must be omitted, got %+v", n)
	}
	if ParseNvidiaSMI("") == nil || len(ParseNvidiaSMI("")) != 0 {
		t.Fatal("empty output should give empty slice")
	}
}

const ioregSample = `+-o AGXAcceleratorG16X  <class AGXAcceleratorG16X, id 0x100000a1f, registered, matched, active, busy 0 (0 ms), retain 60>
    {
      "IOClass" = "AGXAcceleratorG16X"
      "PerformanceStatistics" = {"In use system memory (driver)"=0,"Alloc system memory"=2923610112,"Tiler Utilization %"=9,"Renderer Utilization %"=26,"Device Utilization %"=27,"In use system memory"=953319424}
      "model" = "Apple M4 Pro"
      "gpu-core-count" = 16
    }
`

func TestParseIORegAccelerators(t *testing.T) {
	gpus := ParseIORegAccelerators(ioregSample)
	if len(gpus) != 1 {
		t.Fatalf("want 1 gpu, got %d", len(gpus))
	}
	g := gpus[0]
	if g.Name != "Apple M4 Pro" || g.Vendor != "apple" || !g.MemoryShared {
		t.Fatalf("identity wrong: %+v", g)
	}
	if g.UtilizationPercent == nil || *g.UtilizationPercent != 27 {
		t.Fatalf("must read Device Utilization, got %v", g.UtilizationPercent)
	}
	if g.MemoryUsedBytes == nil || *g.MemoryUsedBytes != 953319424 {
		t.Fatalf("must read 'In use system memory' not the (driver) variant, got %v", g.MemoryUsedBytes)
	}
	if g.CoreCount == nil || *g.CoreCount != 16 {
		t.Fatalf("cores: %v", g.CoreCount)
	}
	if g.MemoryTotalBytes != nil {
		t.Fatal("unified memory has no separate VRAM total")
	}
	if len(ParseIORegAccelerators("")) != 0 {
		t.Fatal("empty output must give no GPUs")
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadDRMSysfs(t *testing.T) {
	root := t.TempDir()
	amd := filepath.Join(root, "card1", "device")
	write(t, filepath.Join(amd, "vendor"), "0x1002")
	write(t, filepath.Join(amd, "uevent"), "DRIVER=amdgpu\nPCI_ID=1002:7550")
	write(t, filepath.Join(amd, "gpu_busy_percent"), "63")
	write(t, filepath.Join(amd, "mem_info_vram_used"), "4294967296")
	write(t, filepath.Join(amd, "mem_info_vram_total"), "17163091968")
	write(t, filepath.Join(amd, "hwmon", "hwmon3", "temp1_input"), "61000")
	write(t, filepath.Join(amd, "hwmon", "hwmon3", "power1_average"), "212000000")
	nv := filepath.Join(root, "card0", "device")
	write(t, filepath.Join(nv, "vendor"), "0x10de")
	write(t, filepath.Join(nv, "uevent"), "PCI_ID=10DE:2D04")
	// Connector directories must be ignored.
	write(t, filepath.Join(root, "card1-DP-1", "status"), "connected")

	write(t, filepath.Join(amd, "gpu_metrics"), "\x78\x00\x01\x03") // format 1: a graphics card
	apu := filepath.Join(t.TempDir(), "drm")
	write(t, filepath.Join(apu, "card0", "device", "vendor"), "0x1002")
	write(t, filepath.Join(apu, "card0", "device", "gpu_metrics"), "\x88\x00\x02\x04")
	write(t, filepath.Join(apu, "card0", "device", "hwmon", "hwmon1", "power1_input"), "9000000")
	if g := ReadDRMSysfs(apu); len(g) != 1 || !g[0].PowerIncludesCPU {
		t.Fatalf("a processor with graphics measures the whole chip: %+v", g)
	}

	gpus := ReadDRMSysfs(root)
	if len(gpus) == 2 && gpus[1].PowerIncludesCPU {
		t.Fatal("a graphics card does not include the processor")
	}
	if len(gpus) != 2 {
		t.Fatalf("want 2 gpus, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Vendor != "nvidia" || gpus[0].UtilizationPercent != nil {
		t.Fatalf("nvidia sysfs entry must be name-only: %+v", gpus[0])
	}
	a := gpus[1]
	if a.Vendor != "amd" || a.Name != "AMD GPU (1002:7550)" {
		t.Fatalf("amd identity wrong: %+v", a)
	}
	if *a.UtilizationPercent != 63 || *a.MemoryUsedBytes != 4294967296 || *a.MemoryTotalBytes != 17163091968 {
		t.Fatalf("amd values wrong: %+v", a)
	}
	if *a.TemperatureC != 61 || *a.PowerWatts != 212 {
		t.Fatalf("amd hwmon wrong: temp=%v power=%v", *a.TemperatureC, *a.PowerWatts)
	}
	if ReadDRMSysfs(filepath.Join(root, "missing")) != nil {
		t.Fatal("missing root must yield nil")
	}
}

func TestMerge(t *testing.T) {
	util := 12.0
	detailed := []GPU{{Name: "NVIDIA GeForce RTX 5060", Vendor: "nvidia", UtilizationPercent: &util, Source: "nvidia-smi"}}
	basic := []GPU{
		{Name: "NVIDIA GeForce RTX 5060", Vendor: "nvidia", Source: "registry"},
		{Name: "AMD Radeon(TM) Graphics", Vendor: "amd", Source: "registry"},
		{Name: "Microsoft Basic Display Adapter", Vendor: "other", Source: "registry"},
		{Name: "Parsec Virtual Display Adapter", Vendor: "other", Source: "registry"},
	}
	got := Merge(detailed, basic)
	if len(got) != 2 {
		t.Fatalf("want detailed NVIDIA + AMD iGPU, got %+v", got)
	}
	if got[0].Source != "nvidia-smi" || got[1].Vendor != "amd" {
		t.Fatalf("unexpected merge order/content: %+v", got)
	}

	// Linux: a name-only sysfs NVIDIA placeholder collapses into the nvidia-smi entry.
	got = Merge(detailed, []GPU{{Name: "NVIDIA GPU (10DE:2D04)", Vendor: "nvidia", Source: "sysfs"}})
	if len(got) != 1 {
		t.Fatalf("placeholder should merge, got %+v", got)
	}
}

func TestVendorFromName(t *testing.T) {
	cases := map[string]string{
		"AMD Radeon RX 9070 XT":   "amd",
		"NVIDIA GeForce RTX 5060": "nvidia",
		"Intel(R) Arc(TM) A380":   "intel",
		"Apple M4 Pro":            "apple",
		"Matrox G200eR":           "other",
	}
	for in, want := range cases {
		if got := VendorFromName(in); got != want {
			t.Errorf("%q: got %s want %s", in, got, want)
		}
	}
}
