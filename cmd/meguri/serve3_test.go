package main

import "testing"

func TestRequireLoopbackListen(t *testing.T) {
	cases := []struct {
		listen   string
		allowLAN bool
		wantErr  bool
	}{
		{"127.0.0.1:8080", false, false},
		{"127.0.0.1:8080", true, false},
		{"localhost:8080", false, false},
		{"[::1]:8080", false, false},
		{":8080", false, true},
		{":8080", true, false},
		{"0.0.0.0:8080", false, true},
		{"0.0.0.0:8080", true, false},
		{"192.168.1.10:8080", false, true},
		{"192.168.1.10:8080", true, false},
		{"10.0.0.5:8080", true, false},
		{"8.8.8.8:8080", true, true}, // public IP: --allow-lan never opens it
		{"8.8.8.8:8080", false, true},
		{"not-an-address", false, true},
	}
	for _, tc := range cases {
		err := requireLoopbackListen(tc.listen, tc.allowLAN)
		if (err != nil) != tc.wantErr {
			t.Errorf("requireLoopbackListen(%q, allowLAN=%v): err=%v, wantErr=%v", tc.listen, tc.allowLAN, err, tc.wantErr)
		}
	}
}

func TestServe3FlagsAllowLAN(t *testing.T) {
	_, _, _, allowLAN, _ := serve3Flags([]string{"--listen", "0.0.0.0:18099", "--allow-lan"})
	if !allowLAN {
		t.Fatal("--allow-lan flag was not parsed")
	}
	_, _, _, allowLAN2, _ := serve3Flags([]string{})
	if allowLAN2 {
		t.Fatal("--allow-lan must default to off")
	}
}
