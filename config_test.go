package mic

import (
	"math"
	"testing"
)

func TestConfigDefaults(t *testing.T) {
	c, err := Config{}.normalize(48000)
	if err != nil || c.Channels != 1 || c.Buffer != 96000 {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestConfigRejectsBadDimensions(t *testing.T) {
	for _, c := range []Config{
		{Channels: -1},
		{Channels: maxChannels + 1},
		{Buffer: -1},
		{Channels: 2, Buffer: math.MaxInt},
		{Channels: 64, Buffer: maxBufferSamples/64 + 1},
	} {
		if _, err := c.normalize(48000); err == nil {
			t.Errorf("%+v: no error", c)
		}
	}
	if _, err := (Config{Channels: 64, Buffer: maxBufferSamples / 64}).normalize(48000); err != nil {
		t.Errorf("largest allowed config rejected: %v", err)
	}
}

func TestConfigRejectsBadDeviceRates(t *testing.T) {
	for _, rate := range []int{0, -48000, 8, minRate - 1, maxRate + 1} {
		if _, err := (Config{}).normalize(rate); err == nil {
			t.Errorf("rate %d: no error", rate)
		}
	}
}

func TestConfigAcceptsTheRateBounds(t *testing.T) {
	for _, rate := range []int{minRate, 8000, 768000, maxRate} {
		if _, err := (Config{}).normalize(rate); err != nil {
			t.Errorf("rate %d: %v", rate, err)
		}
	}
}
