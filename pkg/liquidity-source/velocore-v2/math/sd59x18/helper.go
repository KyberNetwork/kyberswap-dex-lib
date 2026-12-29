package sd59x18

func (z *SD59x18) Add(x, y *SD59x18) *SD59x18 {
	z.value.Add(&x.value, &y.value)
	return z
}

func (z *SD59x18) Sub(x, y *SD59x18) *SD59x18 {
	z.value.Sub(&x.value, &y.value)
	return z
}

func (z *SD59x18) Lt(x, y *SD59x18) bool {
	return x.value.Slt(&y.value)
}

func (z *SD59x18) Gt(x, y *SD59x18) bool {
	return x.value.Sgt(&y.value)
}

func (z *SD59x18) Ternary(cond bool, x, y *SD59x18) *SD59x18 {
	if cond {
		z.value = x.value
	} else {
		z.value = y.value
	}
	return z
}
