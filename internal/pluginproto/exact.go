package pluginproto

import (
	"math"
	"strconv"
)

// float is written with a decimal point or an exponent, so that 2.0 does not
// arrive as the whole number 2.
type float float64

// MarshalJSON writes the number. JSON has no infinity and no NaN.
func (f float) MarshalJSON() ([]byte, error) {
	v := float64(f)
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return nil, &UnsupportedNumberError{Value: v}
	}
	// The exponent form is read as a float whatever its digits are.
	return []byte(strconv.FormatFloat(v, 'e', -1, 64)), nil
}

// UnsupportedNumberError reports a number the protocol cannot carry.
type UnsupportedNumberError struct{ Value float64 }

func (e *UnsupportedNumberError) Error() string {
	return "the number " + strconv.FormatFloat(e.Value, 'g', -1, 64) + " cannot be given to a plugin"
}

// Settings returns a copy of the settings in which every float64 stays one on
// the other side. m is not changed.
func Settings(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = exact(v)
	}
	return out
}

func exact(v any) any {
	switch v := v.(type) {
	case float64:
		return float(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = exact(v[i])
		}
		return out
	case map[string]any:
		return Settings(v)
	}
	return v
}
