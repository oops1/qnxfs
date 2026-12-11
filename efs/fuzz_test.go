package efs

import "testing"

func FuzzParse(f *testing.F) {
	f.Add(buildFixture(f, LittleEndian, 2).img)
	f.Add(buildFixture(f, BigEndian, 6).img[:3*4096])
	f.Fuzz(func(t *testing.T, d []byte) {
		exercise(d)
	})
}
