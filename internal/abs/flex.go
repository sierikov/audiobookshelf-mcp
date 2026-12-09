package abs

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FlexString is a string that also decodes from a JSON number or null.
// Metadata providers disagree on shape: FantLab sends publishedYear as a
// number, Audible as a string. A number keeps its literal text, so 1961
// becomes "1961" and null becomes "".
type FlexString string

// UnmarshalJSON implements [json.Unmarshaler].
func (f *FlexString) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		*f = FlexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	*f = FlexString(n)
	return nil
}

// FlexStrings is a list of strings that also decodes from a JSON string or
// null. Some providers send tags as one comma-separated string; it is split
// on commas, each part trimmed and empty parts dropped. null becomes nil.
type FlexStrings []string

// UnmarshalJSON implements [json.Unmarshaler].
func (f *FlexStrings) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		var parts FlexStrings
		for part := range strings.SplitSeq(s, ",") {
			if part = strings.TrimSpace(part); part != "" {
				parts = append(parts, part)
			}
		}
		*f = parts
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*f = list
	return nil
}

// FlexSeries is a book's list of series. An expanded item carries an array,
// other responses a single object, and a book with no series may carry null.
// A single object becomes a list of one and null becomes nil.
type FlexSeries []SeriesRef

// UnmarshalJSON implements [json.Unmarshaler]. If data is neither shape, the
// error has both reasons, since only one of them names the real problem.
func (f *FlexSeries) UnmarshalJSON(data []byte) error {
	var list []SeriesRef
	listErr := json.Unmarshal(data, &list)
	if listErr == nil {
		*f = list
		return nil
	}
	var one SeriesRef
	if err := json.Unmarshal(data, &one); err != nil {
		return fmt.Errorf("neither a list of series (%w) nor one series (%w)", listErr, err)
	}
	*f = FlexSeries{one}
	return nil
}
