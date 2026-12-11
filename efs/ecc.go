package efs

// Header ECC: three Hamming codes over header fields.
//
// Byte 12 covers bytes 18..23 (reserve, text offset, text size),
// byte 13 covers the next pointer (24..27), byte 14 the super
// pointer (28..31). Data bit i is bit i%8 of byte i/8 of the
// field; it gets the i-th Hamming position (3, 5, 6, 7, 9, ...)
// and the code is the XOR of those positions. Data and code are
// stored inverted, so erased fields give 0xFF. Status words are
// not covered: deleting or the LAST flag never change the ECC.
//
// Some images have no ECC: bytes 12..14 are always 0xFF.

var hammingPos [48]byte

func init() {
	n := 0
	for p := 3; n < len(hammingPos); p++ {
		if p&(p-1) != 0 {
			hammingPos[n] = byte(p)
			n++
		}
	}
}

func hammingInv(b []byte) byte {
	var e byte
	for i, c := range b {
		c = ^c
		for k := 0; c != 0; k, c = k+1, c>>1 {
			if c&1 != 0 {
				e ^= hammingPos[i*8+k]
			}
		}
	}
	return ^e
}

// HeaderECC computes bytes 12..14 of a 32-byte extent header.
func HeaderECC(h []byte) [3]byte {
	_ = h[HeadSize-1]
	return [3]byte{hammingInv(h[18:24]), hammingInv(h[24:28]), hammingInv(h[28:32])}
}

var noECC = [3]byte{0xff, 0xff, 0xff}

// ECCStats counts headers with valid, bad and no ECC.
func (img *Image) ECCStats() (valid, bad, none int) {
	for ui := range img.Units {
		for hi := range img.Units[ui].Heads {
			h := &img.Units[ui].Heads[hi]
			switch {
			case !img.HasECC && h.ECC == noECC:
				none++
			case h.ECCValid:
				valid++
			default:
				bad++
			}
		}
	}
	return
}

// VerifyECC counts headers whose ECC breaks the image convention.
func (img *Image) VerifyECC() (bad int) {
	_, bad, _ = img.ECCStats()
	return bad
}

// seal writes the ECC bytes in the image convention.
func (img *Image) seal(hb []byte) {
	e := noECC
	if img.HasECC {
		e = HeaderECC(hb)
	}
	copy(hb[12:15], e[:])
}
