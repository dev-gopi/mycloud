package main

import "testing"

func TestValidateQEMUInfo(t *testing.T) {
	valid := []byte(`{"format":"qcow2","virtual-size":21474836480}`)
	if err := validateQEMUInfo(valid); err != nil {
		t.Fatalf("valid standalone QCOW2 image rejected: %v", err)
	}
	cases := []struct {
		name string
		data []byte
	}{
		{name: "other format", data: []byte(`{"format":"raw","virtual-size":1024}`)},
		{name: "backing file", data: []byte(`{"format":"qcow2","virtual-size":1024,"backing-filename":"base.qcow2"}`)},
		{name: "external data file", data: []byte(`{"format":"qcow2","virtual-size":1024,"data-file":"external.raw"}`)},
		{name: "missing virtual size", data: []byte(`{"format":"qcow2"}`)},
		{name: "invalid JSON", data: []byte(`not-json`)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := validateQEMUInfo(testCase.data); err == nil {
				t.Fatal("invalid qemu-img inspection result was accepted")
			}
		})
	}
}
