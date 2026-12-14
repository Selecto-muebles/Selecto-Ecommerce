package domain

import (
	"errors"
	"strings"
)

// ErrPostalCodeProvinceMismatch means the postal code cannot belong to the
// province the customer wrote. Free shipping depends on the postal code, so a
// customer could otherwise claim a free zone they do not live in.
var ErrPostalCodeProvinceMismatch = errors.New("postal code does not match province")

// province describes one Argentine province: its CPA letter (the first letter
// of a full postal code such as C1425ABC, the same as ISO 3166-2:AR) and the
// first digit of every 4-digit postal code it uses. The digits are kept broad
// on purpose: neighbouring provinces share thousands, and a legitimate
// customer must never be rejected. Only a clearly impossible pair is blocked.
type province struct {
	letter    byte
	thousands string
	names     []string
}

var provinces = []province{
	{'A', "4", []string{"salta"}},
	{'B', "12678", []string{"buenos aires", "bs as", "bsas", "ba", "pba", "gba"}},
	{'C', "1", []string{"ciudad autonoma de buenos aires", "ciudad autonoma buenos aires", "ciudad de buenos aires", "caba", "capital federal", "cap fed", "capital", "buenos aires", "bs as", "bsas", "ba"}},
	{'D', "56", []string{"san luis"}},
	{'E', "23", []string{"entre rios"}},
	{'F', "5", []string{"la rioja"}},
	{'G', "2345", []string{"santiago del estero", "sgo del estero", "stgo del estero"}},
	{'H', "3", []string{"chaco"}},
	{'J', "5", []string{"san juan"}},
	{'K', "45", []string{"catamarca"}},
	{'L', "68", []string{"la pampa"}},
	{'M', "5", []string{"mendoza"}},
	{'N', "3", []string{"misiones"}},
	{'P', "3", []string{"formosa"}},
	{'Q', "8", []string{"neuquen"}},
	{'R', "8", []string{"rio negro"}},
	{'S', "236", []string{"santa fe"}},
	{'T', "4", []string{"tucuman"}},
	{'U', "89", []string{"chubut"}},
	{'V', "9", []string{"tierra del fuego"}},
	{'W', "3", []string{"corrientes"}},
	{'X', "256", []string{"cordoba"}},
	{'Y', "4", []string{"jujuy"}},
	{'Z', "9", []string{"santa cruz"}},
}

var provincePrefixes = []string{"provincia de ", "provincia del ", "provincia ", "pcia de ", "pcia ", "prov de ", "prov "}

// PostalCodeMatchesProvince reports whether the postal code can belong to the
// province. A province name it does not recognise is accepted: the rule only
// blocks pairs it can prove wrong. A full CPA is checked by its letter; a
// 4-digit code by its first digit.
func PostalCodeMatchesProvince(rawPostalCode, rawProvince string) bool {
	candidates := provincesNamed(rawProvince)
	if len(candidates) == 0 {
		return true
	}
	code, err := NormalizePostalCode(rawPostalCode)
	if err != nil {
		return true // the postal code rule reports this error on its own
	}
	value := strings.ToUpper(strings.ReplaceAll(strings.Join(strings.Fields(rawPostalCode), ""), "-", ""))
	cpaLetter := byte(0)
	if len(value) == 8 {
		cpaLetter = value[0]
	}
	thousand := byte('0' + code/1000)
	for _, candidate := range candidates {
		if cpaLetter != 0 {
			if candidate.letter == cpaLetter {
				return true
			}
			continue
		}
		if strings.IndexByte(candidate.thousands, thousand) >= 0 {
			return true
		}
	}
	return false
}

func provincesNamed(raw string) []province {
	name := normalizeProvinceName(raw)
	if name == "" {
		return nil
	}
	var matches []province
	for _, candidate := range provinces {
		for _, known := range candidate.names {
			if name == known || (known == "tierra del fuego" && strings.HasPrefix(name, known)) {
				matches = append(matches, candidate)
				break
			}
		}
	}
	return matches
}

func normalizeProvinceName(raw string) string {
	replacer := strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n", ".", " ", ",", " ", "-", " ")
	name := strings.Join(strings.Fields(replacer.Replace(strings.ToLower(raw))), " ")
	for _, prefix := range provincePrefixes {
		if strings.HasPrefix(name, prefix) {
			name = strings.TrimPrefix(name, prefix)
			break
		}
	}
	return name
}
