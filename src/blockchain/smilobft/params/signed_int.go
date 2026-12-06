package params

import (
	"fmt"
	"math/big"
	"strings"
)

// SignedHexOrDecimal256 is a signed 256 bit integer which is written in JSON as a hex or decimal string, with an
// optional sign ("0x1a", "26", "-0x1a", "-26").
//
// go-ethereum's math.HexOrDecimal256 writes a negative number as "-0x1a" and does not read it back (Autonity's
// version of that package does since 0.14.0). The inflation curve convexity of the inflation controller (an int256
// of the contract) is negative by default, so a chain config which has it could be written to the database and not
// read again.
type SignedHexOrDecimal256 big.Int

// UnmarshalText implements encoding.TextUnmarshaler.
func (i *SignedHexOrDecimal256) UnmarshalText(input []byte) error {
	s := strings.TrimSpace(string(input))
	negative := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	base := 10
	if len(s) >= 2 && (s[:2] == "0x" || s[:2] == "0X") {
		base, s = 16, s[2:]
	}
	value := new(big.Int)
	if s != "" {
		var ok bool
		if value, ok = new(big.Int).SetString(s, base); !ok {
			return fmt.Errorf("invalid hex or decimal integer %q", input)
		}
	}
	if negative {
		value.Neg(value)
	}
	// an int256 of the contract
	if value.BitLen() > 255 {
		return fmt.Errorf("integer %q does not fit in 256 bits", input)
	}
	*i = SignedHexOrDecimal256(*value)
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (i *SignedHexOrDecimal256) MarshalText() ([]byte, error) {
	if i == nil {
		return []byte("0x0"), nil
	}
	return []byte(fmt.Sprintf("%#x", (*big.Int)(i))), nil
}
