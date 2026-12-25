package text

import (
	"math"
	"testing"
	"time"
)

func check(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", name, got, want)
	}
}

func TestSize(t *testing.T) {
	for _, c := range []struct {
		bytes int64
		want  string
	}{
		{-1, "0 B"},
		{0, "0 B"},
		{1, "1 B"},
		{1023, "1023 B"},
		{1024, "1,0 KB"},
		{1536, "1,5 KB"},
		{1<<20 - 52, "1023,9 KB"},
		{1<<20 - 1, "1,0 MB"},
		{1 << 20, "1,0 MB"},
		{1395864371, "1,3 GB"},
		{1 << 40, "1,0 TB"},
		{1 << 50, "1,0 PB"},
		{math.MaxInt64, "8,0 EB"},
	} {
		check(t, "Size", Size(c.bytes), c.want)
	}
}

func TestSpeedAndProgress(t *testing.T) {
	check(t, "Speed", Speed(0), "0 B/s")
	check(t, "Speed", Speed(-5), "0 B/s")
	check(t, "Speed", Speed(39950000), "38,1 MB/s")
	check(t, "SizeProgress", SizeProgress(0, 1024), "0 B de 1,0 KB")
}

func TestPercent(t *testing.T) {
	for _, c := range []struct {
		done, total int64
		want        string
	}{
		{0, 100, "0%"},
		{-1, 100, "0%"},
		{29, 100, "29%"},
		{50 << 20, 100 << 20, "50%"},
		{999, 1000, "99%"},
		{math.MaxInt64 - 1, math.MaxInt64, "99%"},
		{100, 100, "100%"},
		{101, 100, "100%"},
		{0, 0, "100%"},
	} {
		check(t, "Percent", Percent(c.done, c.total), c.want)
	}
}

func TestRemaining(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, "0 s"},
		{0, "0 s"},
		{time.Millisecond, "1 s"},
		{49 * time.Second, "49 s"},
		{59 * time.Second, "59 s"},
		{59*time.Second + 1, "1 min"},
		{60 * time.Second, "1 min"},
		{61 * time.Second, "2 min"},
		{3 * time.Minute, "3 min"},
		{59 * time.Minute, "59 min"},
		{time.Hour, "1 h 00 min"},
		{65 * time.Minute, "1 h 05 min"},
		{25 * time.Hour, "25 h 00 min"},
		{math.MaxInt64, "2562047 h 48 min"},
	} {
		check(t, "Remaining", Remaining(c.d), c.want)
	}
}

func TestCounts(t *testing.T) {
	check(t, "Files", Files(0), "0 arquivos")
	check(t, "Files", Files(1), "1 arquivo")
	check(t, "Files", Files(2), "2 arquivos")
	check(t, "Items", Items(1), "1 item")
	check(t, "Items", Items(2), "2 itens")
	check(t, "FolderCount", FolderCount(12, 340), "12/340")
	check(t, "PendingItems", PendingItems(1), "1 item será enviado")
	check(t, "PendingItems", PendingItems(2), "2 itens serão enviados")
	check(t, "ConfirmStops", ConfirmStops(0), "Nenhuma transferência em andamento.")
	check(t, "ConfirmStops", ConfirmStops(1), "1 transferência será interrompida.")
	check(t, "ConfirmStops", ConfirmStops(3), "3 transferências serão interrompidas.")
	check(t, "WaitSeconds", WaitSeconds(0), "Aguarde um momento.")
	check(t, "WaitSeconds", WaitSeconds(1), "Aguarde 1 segundo.")
	check(t, "WaitSeconds", WaitSeconds(60), "Aguarde 60 segundos.")
	check(t, "NotDelivered", NotDelivered(1), "1 arquivo não foi entregue")
	check(t, "DownloadsFailed", DownloadsFailed(2), "2 downloads falharam")
	check(t, "StatsSent", StatsSent(1, 10<<20), "Enviados: 1 arquivo, 10,0 MB")
	check(t, "StatsReceived", StatsReceived(2, 0), "Recebidos: 2 arquivos, 0 B")
	check(t, "ScrollPosition", ScrollPosition(1, 10, 500), "1–10 / 500")
}
