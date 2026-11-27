package billing

import (
	"math/big"
	"regexp"
	"time"
	_ "time/tzdata"
)

// SalesPolicy 只由 Business 保存和判档；倍率是四位定点字符串。
type SalesPolicy struct {
	Timezone   string `json:"timezone"`
	Start      string `json:"start"`
	End        string `json:"end"`
	Multiplier string `json:"multiplier"`
}

// PriceAt 先将销售单价舍入到六位，再交给既有 Token/按张算法；从不处理成本。
func (p *SalesPolicy) PriceAt(base Price, accepted time.Time) (Price, string, Ratio, error) {
	if base < 0 || base > MaxUnitPrice || accepted.IsZero() || p.Validate() != nil {
		return 0, "", 0, ErrValidation
	}
	tier, multiplier := "normal", FullPrice
	if p != nil {
		location, err := time.LoadLocation(p.Timezone)
		if err != nil {
			return 0, "", 0, ErrValidation
		}
		clock := accepted.In(location).Format("15:04")
		offPeak := clock >= p.Start && clock < p.End
		if p.Start > p.End {
			offPeak = clock >= p.Start || clock < p.End
		}
		if offPeak {
			tier = "off_peak"
			multiplier, _ = ParseRatio(p.Multiplier)
		}
	}
	product := new(big.Int).Mul(big.NewInt(int64(base)), big.NewInt(int64(multiplier)))
	effective, err := boundedCost(divRoundHalfUp(product, bigRatioScale))
	return effective, tier, multiplier, err
}

var salesClock = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)

func (p *SalesPolicy) Validate() error {
	if p == nil {
		return nil
	}
	if p.Timezone == "" || len(p.Timezone) > 100 || p.Timezone == "Local" || !salesClock.MatchString(p.Start) || !salesClock.MatchString(p.End) || p.Start == p.End {
		return ErrValidation
	}
	if _, err := time.LoadLocation(p.Timezone); err != nil {
		return ErrValidation
	}
	ratio, err := ParseRatio(p.Multiplier)
	if err != nil || ratio <= 0 || ratio > FullPrice {
		return ErrValidation
	}
	return nil
}
