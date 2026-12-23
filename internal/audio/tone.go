package audio

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strings"
	"time"
)

// toneFormat is the test sound's: what every codec plays.
var toneFormat = Format{Tag: FormatPCM, Channels: 2, SamplesPerSec: 48000,
	AvgBytesPerSec: 192000, BlockAlign: 4, BitsPerSample: 16}

// tone is the test sound: two notes, rising, with soft edges so that they do
// not click.
func tone() []byte {
	const rate, note = 48000, 48000 * 6 / 10
	out := make([]byte, 0, 2*note*4)
	for _, hz := range []float64{523.25, 783.99} {
		for i := 0; i < note; i++ {
			edge := math.Min(1, math.Min(float64(i), float64(note-i))/(rate/50))
			v := int16(9000 * edge * math.Sin(2*math.Pi*hz*float64(i)/rate))
			lo, hi := byte(uint16(v)), byte(uint16(v)>>8)
			out = append(out, lo, hi, lo, hi)
		}
	}
	return out
}

// PlayTest plays the test sound on d and waits for it to end. An output a
// session holds is busy, and says so.
func PlayTest(d Device) error {
	PrepareMixer(d.Card)
	cmd := exec.Command(tool("aplay"), "-q", "-D", d.ALSA(), "-t", "raw",
		"-f", toneFormat.alsaFormat(), "-c", fmt.Sprint(toneFormat.Channels),
		"-r", fmt.Sprint(toneFormat.SamplesPerSec))
	cmd.Stdin = bytes.NewReader(tone())
	var msg bytes.Buffer
	cmd.Stderr = &msg
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := time.AfterFunc(6*time.Second, func() { _ = cmd.Process.Kill() })
	defer stop.Stop()
	if err := cmd.Wait(); err != nil {
		if s, _, _ := strings.Cut(strings.TrimSpace(msg.String()), "\n"); s != "" {
			return errors.New(s)
		}
		return err
	}
	return nil
}
