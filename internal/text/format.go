package text

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Size formats a number of bytes in binary steps with one decimal, such as
// "1023 B" or "1,3 GB". Values below zero count as zero.
func Size(bytes int64) string {
	if bytes < 1024 {
		return strconv.FormatInt(max(bytes, 0), 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB", "PB", "EB"}
	value, unit := float64(bytes)/1024, 0
	// 1023.95 and more would be printed as 1024.0 of this unit.
	for value >= 1023.95 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	return strings.Replace(strconv.FormatFloat(value, 'f', 1, 64), ".", ",", 1) + " " + units[unit]
}

// SizeProgress formats the bytes done of the bytes in total.
func SizeProgress(done, total int64) string {
	return Size(done) + " de " + Size(total)
}

// Speed formats a transfer speed, such as "38,1 MB/s".
func Speed(bytesPerSecond float64) string {
	return Size(int64(bytesPerSecond)) + "/s"
}

// Percent formats how much of total is done, rounded down, so that 100% means
// that nothing is missing. An item of no bytes counts as complete.
func Percent(done, total int64) string {
	percent := int64(100)
	if done < total {
		percent = int64(float64(max(done, 0)) * 100 / float64(total))
		percent = min(percent, 99)
	}
	return strconv.FormatInt(percent, 10) + "%"
}

// Remaining formats the time a transfer still needs, such as "49 s", "3 min"
// or "1 h 05 min". It rounds up to whole seconds, and from one minute on to
// whole minutes.
func Remaining(d time.Duration) string {
	seconds := ceil(max(d, 0), time.Second)
	if seconds < 60 {
		return strconv.FormatInt(seconds, 10) + " s"
	}
	minutes := ceil(d, time.Minute)
	if minutes < 60 {
		return strconv.FormatInt(minutes, 10) + " min"
	}
	return fmt.Sprintf("%d h %02d min", minutes/60, minutes%60)
}

// ceil is d in units, rounded up, without overflow for very long durations.
func ceil(d, unit time.Duration) int64 {
	n := int64(d / unit)
	if d%unit > 0 {
		n++
	}
	return n
}

// Files formats a number of files, such as "1 arquivo" or "2 arquivos".
func Files(n int64) string {
	return plural(n, "arquivo", "arquivos")
}

// Items formats a number of items, such as "1 item" or "2 itens".
func Items(n int) string {
	return plural(n, "item", "itens")
}

// FolderCount formats how many files of a folder were delivered.
func FolderCount(delivered, total int) string {
	return strconv.Itoa(delivered) + "/" + strconv.Itoa(total)
}

// plural writes n before the word that agrees with it.
func plural[N int | int64](n N, one, many string) string {
	word := many
	if n == 1 {
		word = one
	}
	return strconv.FormatInt(int64(n), 10) + " " + word
}
