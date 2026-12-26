package clock

import (
	"os"
	"syscall"
	"time"
	"unsafe"
)

func setSystemClock(t time.Time) error {
	tv := syscall.NsecToTimeval(t.UnixNano())
	return syscall.Settimeofday(&tv)
}

// rtcSetTime is RTC_SET_TIME, _IOW('p', 0x0a, struct rtc_time).
const rtcSetTime = 0x4024700a

// setClockChip sets the machine's clock chip, to UTC, which is how the kernel
// reads it at start-up.
func setClockChip(t time.Time) error {
	f, err := os.Open("/dev/rtc0")
	if err != nil {
		return err
	}
	defer f.Close()
	t = t.UTC()
	// struct rtc_time: sec, min, hour, mday, mon, year, wday, yday, isdst.
	v := [9]int32{int32(t.Second()), int32(t.Minute()), int32(t.Hour()), int32(t.Day()), int32(t.Month()) - 1, int32(t.Year()) - 1900}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), rtcSetTime, uintptr(unsafe.Pointer(&v))); e != 0 {
		return e
	}
	return nil
}
