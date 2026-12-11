package efs

import (
	"encoding/hex"
	"testing"
)

// Headers from real images: hex, then a note.
var realHeaders = [][2]string{
	{"3efd00003efd00003efd0000dfffffffffffff0000001000ffffffffffffffff", "sys unit info"},
	{"3efd00003efd00003efd0000e4ffffffffffff0001005000ffffffffffffffff", "sys unit logi"},
	{"3efd00003efd00003efd0000f4ffffffffffff0003001800ffffffffffffffff", "sys boot"},
	{"befd0000befd0000befd0000e4ffffffffffff0001005000ffffffffffffffff", "sys logi, last"},
	{"3efe00003efe00003efe0000c3ffffffffffff0004002c00ffffffffffffffff", "dir root"},
	{"3cfe00003cfe00003cfe0000d6ebffffffffff000500200001000600ffffffff", "dir next"},
	{"3efe00003efe00003efe0000edffffffffffff0040002400ffffffffffffffff", "dir no next"},
	{"3cfe00003cfe00003cfe0000fbecffffffffff000f072c000e000600ffffffff", "dir next"},
	{"3cfe00003cfe00003cfe0000d5f3ffffffffff0035032c002f000700ffffffff", "dir next"},
	{"3cfe00003cfe00003cfe0000e0ffffffffffff0074062c006b000400ffffffff", "dir next"},
	{"3cfe00003cfe00003cfe0000eaffffffffffff00ac01300095000b00ffffffff", "dir next"},
	{"3cfe00003cfe00003cfe0000dce8ffffffffff0007023400bc000c00ffffffff", "dir next"},
	{"3cfe00003cfe00003cfe0000e5f3ffffffffff008e013c00bd003b00ffffffff", "dir next"},
	{"3cff00003cff00003cff0000d9fcffffffffff000b00004001000b00ffffffff", "file next"},
	{"3cff00003cff00003cff0000c0e3ffffffffff000300004002000300ffffffff", "file next"},
	{"3cff00003cff00003cff0000c0e0ffffffffff000300004003000300ffffffff", "file next"},
	{"3cff00003cff00003cff0000deffffffffffff000301004007000400ffffffff", "file next"},
	{"3cff00003cff00003cff0000e1ffffffffffff00030400403a000700ffffffff", "file next"},
	{"3cff00003cff00003cff0000deffffffffffff00030100406c000400ffffffff", "file next"},
	{"3cff00003cff00003cff0000fff4ffffffffff000305004020000800ffffffff", "file next"},
	{"3cff00003cff00003cff0000deffffffffffff000301004092000400ffffffff", "file next"},
	{"3cff00003cff00003cff0000ffefffffffffff00640400409d000900ffffffff", "file next"},
	{"3cff00003cff00003cff0000e1f1ffffffffff000304004078000700ffffffff", "file next"},
	{"3cff00003cff00003cff0000dfebffffffffff000302004057000500ffffffff", "file next"},
	{"3cff00003cff00003cff0000fff8ffffffffff000305004004000800ffffffff", "file next"},
	{"3cff00003cff00003cff0000fff4ffffffffff000305004011000800ffffffff", "file next"},
	{"3cff00003cff00003cff0000def0ffffffffff000301004025000400ffffffff", "file next"},
	{"bcff0000bcff0000bcff0000caf5ffffffffff000b07c03a02000200ffffffff", "file next, last"},
	{"bcff0000bcff0000bcff0000fdf6ffffffffff000307c03d03000200ffffffff", "file next, last"},
	{"bcff0000bcff0000bcff0000cef6ffffffffff008707801c04000200ffffffff", "file next, last"},
	{"bcff0000bcff0000bcff0000fdffffffffffff000307c03d13000200ffffffff", "file next, last"},
	{"bcff0000bcff0000bcff0000dcffffffffffff00a607c01449000200ffffffff", "file next, last"},
	{"bcff0000bcff0000bcff0000fdffffffffffff00a007a015b7000200ffffffff", "file next, last"},
	{"3eff00003eff00003eff0000ceffffffffffff0003049e20ffffffffffffffff", "file end"},
	{"3eff00003eff00003eff0000e6ffffffffffff000307de02ffffffffffffffff", "file end"},
	{"3eff00003eff00003eff0000deffffffffffff0003037c0cffffffffffffffff", "file end"},
	{"3eff00003eff00003eff0000eeffffffffffff000302c419ffffffffffffffff", "file end"},
	{"3eff00003eff00003eff0000d9ffffffffffff001a07c40effffffffffffffff", "file end"},
	{"3eff00003eff00003eff0000caffffffffffff00e7031704ffffffffffffffff", "file end"},
	{"3eff00003eff00003eff0000d5ffffffffffff009f062805ffffffffffffffff", "file end"},
	{"beff0000beff0000beff0000caffffffffffff001f030b00ffffffffffffffff", "file end, last"},
	{"3eff00003eff00003eff0000e3ffffffffffff0056010000ffffffffffffffff", "file empty"},
	{"3eff00003eff00003eff0000fbffffffffffff00ae020000ffffffffffffffff", "file empty"},
}

func TestHeaderECCReal(t *testing.T) {
	for _, c := range realHeaders {
		b, err := hex.DecodeString(c[0])
		if err != nil || len(b) != HeadSize {
			t.Fatalf("bad vector %s", c[0])
		}
		if got := HeaderECC(b); got != [3]byte(b[12:15]) {
			t.Errorf("%s (%s): ecc % x, want % x", c[0], c[1], got, b[12:15])
		}
	}
}

func TestHeaderECCProperties(t *testing.T) {
	b, _ := hex.DecodeString(realHeaders[13][0])
	base := HeaderECC(b)
	// Status words are not covered.
	for i := 0; i < 12*8; i++ {
		c := append([]byte(nil), b...)
		c[i/8] ^= 1 << (i % 8)
		if HeaderECC(c) != base {
			t.Fatalf("status bit %d changes ECC", i)
		}
	}
	// Every covered bit changes its own ECC byte.
	for i := 18 * 8; i < HeadSize*8; i++ {
		c := append([]byte(nil), b...)
		c[i/8] ^= 1 << (i % 8)
		got := HeaderECC(c)
		k := 0
		if i >= 24*8 {
			k = 1 + (i/8-24)/4
		}
		if got[k] == base[k] {
			t.Fatalf("bit %d not covered", i)
		}
	}
	// Erased pointers give erased ECC.
	e := HeaderECC(b)
	if e[2] != 0xff {
		t.Fatalf("null super ecc %#x", e[2])
	}
}

func TestBuilderECC(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		f := buildFixture(t, e, 6)
		img, err := Parse(f.img)
		if err != nil {
			t.Fatal(err)
		}
		if bad := img.VerifyECC(); bad != 0 {
			t.Fatalf("%v: %d bad", e, bad)
		}
	}
}

func TestCheckFixture(t *testing.T) {
	for _, e := range []Endian{LittleEndian, BigEndian} {
		for _, a := range []uint{2, 6} {
			img, err := Parse(buildFixture(t, e, a).img)
			if err != nil {
				t.Fatal(err)
			}
			if err := img.Check(); err != nil {
				t.Errorf("%v/%d: %v", e, a, err)
			}
		}
	}
}
