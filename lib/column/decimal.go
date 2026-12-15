package column

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/ClickHouse/ch-go/proto"

	"github.com/3commas-io/go-decimal"
)

type Decimal struct {
	chType    Type
	scale     int
	precision int
	name      string
	col       proto.Column
}

func (col *Decimal) Name() string {
	return col.name
}

func (col *Decimal) Reset() {
	col.col.Reset()
}

func (col *Decimal) parse(t Type) (_ *Decimal, err error) {
	col.chType = t
	params := strings.Split(t.params(), ",")
	if len(params) != 2 {
		return nil, fmt.Errorf("invalid Decimal format: '%s'", t)
	}
	params[0] = strings.TrimSpace(params[0])
	params[1] = strings.TrimSpace(params[1])

	if col.precision, err = strconv.Atoi(params[0]); err != nil {
		return nil, fmt.Errorf("'%s' is not Decimal type: %s", t, err)
	} else if col.precision < 1 {
		return nil, errors.New("wrong precision of Decimal type")
	}

	if col.scale, err = strconv.Atoi(params[1]); err != nil {
		return nil, fmt.Errorf("'%s' is not Decimal type: %s", t, err)
	} else if col.scale < 0 || col.scale > col.precision {
		return nil, errors.New("wrong scale of Decimal type")
	}
	switch {
	case col.precision <= 9:
		col.col = &proto.ColDecimal32{}
	case col.precision <= 18:
		col.col = &proto.ColDecimal64{}
	case col.precision <= 38:
		col.col = &proto.ColDecimal128{}
	default:
		col.col = &proto.ColDecimal256{}
	}
	return col, nil
}

func (col *Decimal) Type() Type {
	return col.chType
}

func (col *Decimal) ScanType() reflect.Type {
	return scanTypeDecimal
}

func (col *Decimal) Rows() int {
	return col.col.Rows()
}

func (col *Decimal) Row(i int, ptr bool) any {
	value, err := col.row(i)
	if err != nil {
		value = decimal.NaN
	}
	if ptr {
		return &value
	}
	return value
}

func (col *Decimal) row(i int) (decimal.Decimal, error) {
	switch vCol := col.col.(type) {
	case *proto.ColDecimal32:
		v := int64(vCol.Row(i))
		return decimal.NewFromInt128(uint64(v>>63), uint64(v), col.scale)
	case *proto.ColDecimal64:
		v := int64(vCol.Row(i))
		return decimal.NewFromInt128(uint64(v>>63), uint64(v), col.scale)
	case *proto.ColDecimal128:
		v := vCol.Row(i)
		return decimal.NewFromInt128(v.High, v.Low, col.scale)
	case *proto.ColDecimal256:
		v := vCol.Row(i)
		return decimal.NewFromInt256(v.Low.Low, v.Low.High, v.High.Low, v.High.High, col.scale)
	}
	return decimal.Zero, nil
}

func (col *Decimal) ScanRow(dest any, row int) error {
	value, err := col.row(row)
	if err != nil {
		return fmt.Errorf("could not read %s value: %w", col.chType, err)
	}
	switch d := dest.(type) {
	case *decimal.Decimal:
		*d = value
	case **decimal.Decimal:
		*d = new(decimal.Decimal)
		**d = value
	default:
		if scan, ok := dest.(sql.Scanner); ok {
			return scan.Scan(value)
		}
		return &ColumnConverterError{
			Op:   "ScanRow",
			To:   fmt.Sprintf("%T", dest),
			From: "Decimal",
		}
	}
	return nil
}

func (col *Decimal) Append(v any) (nulls []uint8, err error) {
	switch v := v.(type) {
	case []decimal.Decimal:
		nulls = make([]uint8, len(v))
		for i := range v {
			if err := col.append(&v[i]); err != nil {
				return nil, err
			}
		}
	case []*decimal.Decimal:
		nulls = make([]uint8, len(v))
		for i := range v {
			switch {
			case v[i] != nil:
				if err := col.append(v[i]); err != nil {
					return nil, err
				}
			default:
				nulls[i] = 1
				value := decimal.New(0, 0)
				if err := col.append(&value); err != nil {
					return nil, err
				}
			}
		}
	case []string:
		nulls = make([]uint8, len(v))
		for i := range v {
			d, err := decimal.NewFromString(v[i])
			if err != nil {
				return nil, fmt.Errorf("could not convert \"%v\" to decimal: %w", v[i], err)
			}
			if err := col.append(&d); err != nil {
				return nil, err
			}
		}
	case []*string:
		nulls = make([]uint8, len(v))
		for i := range v {
			if v[i] == nil {
				nulls[i] = 1
				value := decimal.New(0, 0)
				if err := col.append(&value); err != nil {
					return nil, err
				}
				continue
			}

			d, err := decimal.NewFromString(*v[i])
			if err != nil {
				return nil, fmt.Errorf("could not convert \"%v\" to decimal: %w", *v[i], err)
			}
			if err := col.append(&d); err != nil {
				return nil, err
			}
		}
	default:
		if valuer, ok := v.(driver.Valuer); ok {
			val, err := valuer.Value()
			if err != nil {
				return nil, &ColumnConverterError{
					Op:   "Append",
					To:   string(col.chType),
					From: fmt.Sprintf("%T", v),
					Hint: "could not get driver.Valuer value",
				}
			}
			return col.Append(val)
		}
		return nil, &ColumnConverterError{
			Op:   "Append",
			To:   string(col.chType),
			From: fmt.Sprintf("%T", v),
		}
	}
	return
}

func (col *Decimal) AppendRow(v any) error {
	value := decimal.New(0, 0)
	switch v := v.(type) {
	case decimal.Decimal:
		value = v
	case *decimal.Decimal:
		if v != nil {
			value = *v
		}
	case string:
		d, err := decimal.NewFromString(v)
		if err != nil {
			return fmt.Errorf("could not convert \"%v\" to decimal: %w", v, err)
		}
		value = d
	case *string:
		if v != nil {
			d, err := decimal.NewFromString(*v)
			if err != nil {
				return fmt.Errorf("could not convert \"%v\" to decimal: %w", *v, err)
			}
			value = d
		}
	case nil:
	default:
		if valuer, ok := v.(driver.Valuer); ok {
			val, err := valuer.Value()
			if err != nil {
				return &ColumnConverterError{
					Op:   "AppendRow",
					To:   string(col.chType),
					From: fmt.Sprintf("%T", v),
					Hint: "could not get driver.Valuer value",
				}
			}
			return col.AppendRow(val)
		}
		return &ColumnConverterError{
			Op:   "AppendRow",
			To:   string(col.chType),
			From: fmt.Sprintf("%T", v),
		}
	}
	return col.append(&value)
}

func (col *Decimal) append(v *decimal.Decimal) error {
	if v.IsNaN() {
		return fmt.Errorf("value NaN cannot be stored in %s", col.chType)
	}
	w, ok := v.Int256(col.scale)
	switch vCol := col.col.(type) {
	case *proto.ColDecimal32:
		n := int64(int32(w[0]))
		sign := uint64(n >> 63)
		if !ok || w != [4]uint64{uint64(n), sign, sign, sign} {
			return fmt.Errorf("value %s overflows Decimal32 (%s)", v.String(), col.chType)
		}
		vCol.Append(proto.Decimal32(n))
	case *proto.ColDecimal64:
		n := int64(w[0])
		sign := uint64(n >> 63)
		if !ok || w != [4]uint64{w[0], sign, sign, sign} {
			return fmt.Errorf("value %s overflows Decimal64 (%s)", v.String(), col.chType)
		}
		vCol.Append(proto.Decimal64(n))
	case *proto.ColDecimal128:
		sign := uint64(int64(w[1]) >> 63)
		if !ok || w[2] != sign || w[3] != sign {
			return fmt.Errorf("value %s overflows Decimal128 (%s)", v.String(), col.chType)
		}
		vCol.Append(proto.Decimal128{Low: w[0], High: w[1]})
	case *proto.ColDecimal256:
		if !ok {
			return fmt.Errorf("value %s overflows Decimal256 (%s)", v.String(), col.chType)
		}
		vCol.Append(proto.Decimal256{
			Low:  proto.UInt128{Low: w[0], High: w[1]},
			High: proto.UInt128{Low: w[2], High: w[3]},
		})
	}
	return nil
}

func (col *Decimal) Decode(reader *proto.Reader, rows int) error {
	return col.col.DecodeColumn(reader, rows)
}

func (col *Decimal) Encode(buffer *proto.Buffer) {
	col.col.EncodeColumn(buffer)
}

func (col *Decimal) Scale() int64 {
	return int64(col.scale)
}

func (col *Decimal) Precision() int64 {
	return int64(col.precision)
}

var _ Interface = (*Decimal)(nil)
