package floorv2

// Circulating supply (Rust: v2::supply).

// Circulating is minted − burned − for_sale − bought_back − dead, checked.
func Circulating(minted, burned, forSale, boughtBack, dead uint64) (uint64, error) {
	x := minted
	for _, y := range []uint64{burned, forSale, boughtBack, dead} {
		if x < y {
			return 0, ErrOverflow
		}
		x -= y
	}
	return x, nil
}

// SBelow is s − x_c − x_k, saturating, at least 1.
func SBelow(s, xc, xk uint64) uint64 {
	v := s
	for _, y := range []uint64{xc, xk} {
		if v < y {
			v = 0
		} else {
			v -= y
		}
	}
	if v < 1 {
		return 1
	}
	return v
}
