package column

import (
	"database/sql"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/3commas-io/go-decimal"
	"github.com/ClickHouse/ch-go/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecimalAppendRowBounds(t *testing.T) {
	for _, tc := range []struct {
		chType Type
		value  string
		fits   bool
	}{
		{"Decimal(9, 2)", "21474836.47", true},
		{"Decimal(9, 2)", "21474836.48", false},
		{"Decimal(9, 2)", "-21474836.48", true},
		{"Decimal(9, 2)", "-21474836.49", false},
		{"Decimal(9, 2)", "42949672.96", false},
		{"Decimal(18, 8)", "92233720368.54775807", true},
		{"Decimal(18, 8)", "92233720368.54775808", false},
		{"Decimal(18, 8)", "-92233720368.54775808", true},
		{"Decimal(18, 8)", "-92233720368.54775809", false},
		{"Decimal(18, 8)", "184467440737.09551616", false},
		{"Decimal(38, 20)", "1701411834604692317", true},
		{"Decimal(38, 20)", "1701411834604692318", false},
		{"Decimal(38, 20)", "-1701411834604692317", true},
		{"Decimal(38, 20)", "-1701411834604692318", false},
		{"Decimal(38, 20)", "5000000000000000000", false},
		{"Decimal(76, 20)", "5000000000000000000", true},
		{"Decimal(76, 40)", "999999999999999999999999999999999999", true},
		{"Decimal(76, 40)", "-999999999999999999999999999999999999", true},
		{"Decimal(76, 70)", "10000000", false},
		{"Decimal(9, 2)", "1e36", false},
	} {
		t.Run(fmt.Sprintf("%s from %s", tc.chType, tc.value), func(t *testing.T) {
			col, err := (&Decimal{}).parse(tc.chType)
			require.NoError(t, err)
			value := decimal.RequireFromString(tc.value)
			err = col.AppendRow(value)
			if !tc.fits {
				require.ErrorContains(t, err, "overflow")
				require.Equal(t, 0, col.Rows())
				return
			}
			require.NoError(t, err)
			var got decimal.Decimal
			require.NoError(t, col.ScanRow(&got, 0))
			assert.True(t, value.Equal(got), "stored %s", got)
		})
	}
}

func TestDecimalRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, chType := range []Type{"Decimal(9, 4)", "Decimal(18, 8)", "Decimal(38, 20)", "Decimal(76, 20)", "Decimal(76, 45)"} {
		col, err := (&Decimal{}).parse(chType)
		require.NoError(t, err)
		digits := min(col.precision, decimal.MaxPrecision)
		values := make([]decimal.Decimal, 20000)
		for i := range values {
			var b strings.Builder
			for range 1 + r.Intn(digits) {
				b.WriteByte(byte('0' + r.Intn(10)))
			}
			d, err := decimal.NewFromString(fmt.Sprintf("%se-%d", b.String(), col.scale))
			require.NoError(t, err)
			if r.Intn(2) == 0 {
				d = d.Neg()
			}
			values[i] = d
		}
		_, err = col.Append(values)
		require.NoError(t, err)
		for i, want := range values {
			var got decimal.Decimal
			require.NoError(t, col.ScanRow(&got, i))
			require.True(t, want.Equal(got), "%s: want %s, got %s", chType, want, got)
			require.True(t, want.Equal(col.Row(i, false).(decimal.Decimal)))
			require.True(t, want.Equal(*col.Row(i, true).(*decimal.Decimal)))
		}
	}
}

func TestDecimalTruncatesToColumnScale(t *testing.T) {
	col, err := (&Decimal{}).parse("Decimal(18, 2)")
	require.NoError(t, err)
	for i, tc := range [][2]string{{"1.239", "1.23"}, {"-1.239", "-1.23"}, {"0.009", "0"}} {
		require.NoError(t, col.AppendRow(tc[0]))
		assert.Equal(t, tc[1], col.Row(i, false).(decimal.Decimal).String())
	}
}

func TestDecimalRejectsNaN(t *testing.T) {
	for _, chType := range []Type{"Decimal(9, 2)", "Decimal(76, 20)", "Nullable(Decimal(38, 20))"} {
		col, err := chType.Column("value", nil)
		require.NoError(t, err)
		require.ErrorContains(t, col.AppendRow(decimal.NaN), "NaN")
		_, err = col.Append([]decimal.Decimal{decimal.NaN})
		require.ErrorContains(t, err, "NaN")
	}
}

func TestDecimalReadBeyondDecimalRange(t *testing.T) {
	col, err := (&Decimal{}).parse("Decimal(76, 0)")
	require.NoError(t, err)
	col.col.(*proto.ColDecimal256).Append(proto.Decimal256{High: proto.UInt128{Low: 1}})

	var got decimal.Decimal
	require.ErrorIs(t, col.ScanRow(&got, 0), decimal.ErrOverflow)
	assert.True(t, col.Row(0, false).(decimal.Decimal).IsNaN())
}

func TestNullableDecimalAppendRow(t *testing.T) {
	value := decimal.RequireFromString("-12.5")
	pointer := &value
	var null *decimal.Decimal

	col, err := Type("Nullable(Decimal(38, 20))").Column("value", nil)
	require.NoError(t, err)
	for _, v := range []any{value, pointer, &pointer, null, &null, nil, decimal.NewNullDecimal(value), decimal.NullDecimal{}} {
		require.NoError(t, col.AppendRow(v))
	}
	for i, want := range []bool{true, true, true, false, false, false, true, false} {
		var got *decimal.Decimal
		require.NoError(t, col.ScanRow(&got, i))
		var gotNull decimal.NullDecimal
		require.NoError(t, col.ScanRow(&gotNull, i))
		assert.Equal(t, want, gotNull.Valid, "row %d", i)
		if !want {
			assert.Nil(t, got, "row %d", i)
			continue
		}
		require.NotNil(t, got, "row %d", i)
		assert.True(t, value.Equal(*got), "row %d: %s", i, got)
		assert.True(t, value.Equal(gotNull.Decimal), "row %d: %s", i, gotNull.Decimal)
	}
}

func TestDecimalScanIntoSQLNull(t *testing.T) {
	col, err := (&Decimal{}).parse("Decimal(38, 20)")
	require.NoError(t, err)
	require.NoError(t, col.AppendRow("12.5"))

	var generic sql.Null[decimal.Decimal]
	require.NoError(t, col.ScanRow(&generic, 0))
	assert.Equal(t, "12.5", generic.V.String())
}

func TestDecimalDoesNotAllocate(t *testing.T) {
	for _, chType := range []Type{"Decimal(18, 8)", "Decimal(38, 20)", "Decimal(76, 20)", "Nullable(Decimal(76, 20))"} {
		col, err := chType.Column("value", nil)
		require.NoError(t, err)
		value := decimal.RequireFromString("104523.57")
		var in any = &value
		for range 1000 {
			require.NoError(t, col.AppendRow(in))
		}
		col.Reset()
		assert.Zero(t, testing.AllocsPerRun(500, func() { _ = col.AppendRow(in) }), "%s append", chType)

		var got decimal.Decimal
		var out any = &got
		assert.Zero(t, testing.AllocsPerRun(500, func() { _ = col.ScanRow(out, 0) }), "%s scan", chType)
	}
}
