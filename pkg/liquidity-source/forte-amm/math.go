package forteamm

import "github.com/holiman/uint256"

// curve is the ALTBC state used by swaps (ALTBCDef plus x), all packed floats.
type curve struct {
	x, b, c, bigC, v, xMin, xMax uint256.Int
}

// dn is ALTBCEquations.calculateDn: (b*x*x)/2 + c*x.
func (s *curve) dn(x *uint256.Int) (r uint256.Int, err error) {
	if r, err = fMul(x, x); err != nil {
		return
	}
	if r, err = fMul(&s.b, &r); err != nil {
		return
	}
	if r, err = fDiv(&r, &float2); err != nil {
		return
	}
	t, err := fMul(&s.c, x)
	if err != nil {
		return
	}
	return fAdd(&r, &t)
}

// xOfNPlus1 is calculateXofNPlus1: 2D / (c + sqrt(c^2 + 2bD)).
func (s *curve) xOfNPlus1(d *uint256.Int) (r uint256.Int, err error) {
	t, err := fMul(&s.c, &s.c)
	if err != nil {
		return
	}
	u, err := fMul(&float2, &s.b)
	if err != nil {
		return
	}
	if u, err = fMul(&u, d); err != nil {
		return
	}
	if t, err = fAdd(&t, &u); err != nil {
		return
	}
	if t, err = fSqrt(&t); err != nil {
		return
	}
	if t, err = fAdd(&s.c, &t); err != nil {
		return
	}
	if r, err = fMul(&float2, d); err != nil {
		return
	}
	return fDiv(&r, &t)
}

// setX applies _updateParameters after x changed: b = V/(x+C), then adjust c.
func (s *curve) setX(x *uint256.Int) error {
	oldB := s.b
	s.x = *x
	t, err := fAdd(x, &s.bigC)
	if err != nil {
		return err
	}
	if s.b, err = fDiv(&s.v, &t); err != nil {
		return err
	}
	if s.x.IsZero() {
		return nil
	}
	// calculateC: c -= (b-oldB)/2*x (b grew) or c += (oldB-b)/2*x
	var first uint256.Int
	if fGt(&s.b, &oldB) {
		if first, err = fSub(&s.b, &oldB); err != nil {
			return err
		}
	} else if first, err = fSub(&oldB, &s.b); err != nil {
		return err
	}
	if first, err = fDiv(&first, &float2); err != nil {
		return err
	}
	if first, err = fMul(&first, x); err != nil {
		return err
	}
	if fGt(&s.b, &oldB) {
		if fGt(&first, &s.c) {
			return ErrInvalidState
		}
		s.c, err = fSub(&s.c, &first)
		return err
	}
	s.c, err = fAdd(&s.c, &first)
	return err
}
