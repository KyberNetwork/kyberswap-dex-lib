package dmm

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// u256 reads a decimal, a negative one as its two's complement.
func u256(s string) *uint256.Int { return uint256.MustFromBig(bignumber.NewBig10(s)) }

func TestGetAmountOut(t *testing.T) {
	t.Parallel()
	type args struct {
		amountIn       *uint256.Int
		reserveIn      *uint256.Int
		reserveOut     *uint256.Int
		vReserveIn     *uint256.Int
		vReserveOut    *uint256.Int
		feeInPrecision *uint256.Int
	}
	tests := []struct {
		name    string
		args    args
		want    *uint256.Int
		wantErr error
	}{
		{
			name: "it should return correct amount out",
			args: args{
				amountIn:       u256("1000000"),
				reserveIn:      u256("76640419139"),
				reserveOut:     u256("74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202296641991668"),
			},
			want:    u256("999659"),
			wantErr: nil,
		},
		{
			name: "it should return correct amount out",
			args: args{
				amountIn:       u256("10000000"),
				reserveIn:      u256("76640419139"),
				reserveOut:     u256("74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202140782934098"),
			},
			want:    u256("9996598"),
			wantErr: nil,
		},
		{
			name: "it should return correct amount out",
			args: args{
				amountIn:       u256("100000000"),
				reserveIn:      u256("76640419139"),
				reserveOut:     u256("74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202106270324662"),
			},
			want:    u256("99965391"),
			wantErr: nil,
		},
		{
			name: "it should return error ErrInsufficientInputAmount when amountIn < 0",
			args: args{
				amountIn:       u256("-1"),
				reserveIn:      u256("76640419139"),
				reserveOut:     u256("74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202106270324662"),
			},
			want:    nil,
			wantErr: ErrInsufficientInputAmount,
		},
		{
			name: "it should return error ErrInsufficientLiquidity when reserveIn = 0",
			args: args{
				amountIn:       u256("1000000"),
				reserveIn:      u256("0"),
				reserveOut:     u256("74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202106270324662"),
			},
			want:    nil,
			wantErr: ErrInsufficientLiquidity,
		},
		{
			name: "it should return error ErrInsufficientLiquidity when reserveIn < 0",
			args: args{
				amountIn:       u256("1000000"),
				reserveIn:      u256("-76640419139"),
				reserveOut:     u256("74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202106270324662"),
			},
			want:    nil,
			wantErr: ErrInsufficientLiquidity,
		},
		{
			name: "it should return error ErrInsufficientLiquidity when reserveOut = 0",
			args: args{
				amountIn:       u256("1000000"),
				reserveIn:      u256("76640419139"),
				reserveOut:     u256("0"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202106270324662"),
			},
			want:    nil,
			wantErr: ErrInsufficientLiquidity,
		},
		{
			name: "it should return error ErrInsufficientLiquidity when reserveOut < 0",
			args: args{
				amountIn:       u256("1000000"),
				reserveIn:      u256("76640419139"),
				reserveOut:     u256("-74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202106270324662"),
			},
			want:    nil,
			wantErr: ErrInsufficientLiquidity,
		},
		{
			name: "it should return error ErrInsufficientLiquidity when amountOut >= reserveOut",
			args: args{
				amountIn:       u256("100000000000000000"),
				reserveIn:      u256("76640419139"),
				reserveOut:     u256("-74588249503"),
				vReserveIn:     u256("14944505875836"),
				vReserveOut:    u256("14942453706200"),
				feeInPrecision: u256("202106270324662"),
			},
			want:    nil,
			wantErr: ErrInsufficientLiquidity,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := GetAmountOut(
				tt.args.amountIn,
				tt.args.reserveIn,
				tt.args.reserveOut,
				tt.args.vReserveIn,
				tt.args.vReserveOut,
				tt.args.feeInPrecision,
			)

			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.want, got)
		})
	}
}
