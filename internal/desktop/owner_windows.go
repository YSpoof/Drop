package desktop

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// tcpTableOwnerModuleConnections is TCP_TABLE_OWNER_MODULE_CONNECTIONS.
	// https://learn.microsoft.com/en-us/windows/win32/api/iprtrmib/ne-iprtrmib-tcp_table_class
	tcpTableOwnerModuleConnections = 7
	// tcpEstablished is MIB_TCP_STATE_ESTAB.
	tcpEstablished = 5
)

// tcpRow is MIB_TCPROW_OWNER_MODULE.
// https://learn.microsoft.com/en-us/windows/win32/api/tcpmib/ns-tcpmib-mib_tcprow_owner_module
type tcpRow struct {
	state            uint32
	localAddr        uint32
	localPort        uint32
	remoteAddr       uint32
	remotePort       uint32
	owningPID        uint32 // the process that bound the socket
	createTimestamp  int64  // when it did, as a FILETIME
	owningModuleInfo [16]uint64
}

// tcpTable is MIB_TCPTABLE_OWNER_MODULE. Go pads it before the rows as C does.
// https://learn.microsoft.com/en-us/windows/win32/api/tcpmib/ns-tcpmib-mib_tcptable_owner_module
type tcpTable struct {
	numEntries uint32
	table      [1]tcpRow
}

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// currentUser returns the security identifier of the user who runs the app.
func currentUser() (string, error) {
	return tokenUser(windows.GetCurrentProcessToken())
}

// connectionUser returns the security identifier of the user whose program
// holds the client end of a connection. It fails with errNoOwner when the
// system lists none.
func connectionUser(client, server netip.AddrPort) (string, error) {
	rows, err := readTCPTable()
	if err != nil {
		return "", fmt.Errorf("table of connections: %w", err)
	}
	for _, row := range rows {
		if row.state == tcpEstablished &&
			rowAddr(row.localAddr, row.localPort) == client && rowAddr(row.remoteAddr, row.remotePort) == server {
			return processUser(row.owningPID, row.createTimestamp)
		}
	}
	return "", errNoOwner
}

// readTCPTable returns the open IPv4 connections of the computer.
func readTCPTable() ([]tcpRow, error) {
	size := uint32(64 << 10)
	for range 5 {
		// The table can grow until the next call. The type of the elements
		// gives the buffer the alignment of a tcpTable.
		buf := make([]uint64, size/8+1024)
		size = uint32(len(buf) * 8)
		status, _, _ := getExtendedTCPTable.Call(
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)),
			0, windows.AF_INET, tcpTableOwnerModuleConnections, 0)
		switch syscall.Errno(status) {
		case windows.ERROR_SUCCESS:
			table := (*tcpTable)(unsafe.Pointer(&buf[0]))
			return unsafe.Slice(&table.table[0], table.numEntries), nil
		case windows.ERROR_INSUFFICIENT_BUFFER: // size is now the one it needs
		default:
			return nil, syscall.Errno(status)
		}
	}
	return nil, windows.ERROR_INSUFFICIENT_BUFFER
}

// rowAddr converts an address and a port of a row. Both are in network byte
// order, the port in the first two bytes.
func rowAddr(addr, port uint32) netip.AddrPort {
	var ip, p [4]byte
	binary.NativeEndian.PutUint32(ip[:], addr)
	binary.NativeEndian.PutUint32(p[:], port)
	return netip.AddrPortFrom(netip.AddrFrom4(ip), binary.BigEndian.Uint16(p[:]))
}

// processUser returns the security identifier of the user of the process that
// bound a socket at the time bound, a FILETIME. The process can be gone while a
// child still holds the socket, and its number can belong to another one, which
// was then created after that time.
func processUser(pid uint32, bound int64) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", fmt.Errorf("process %d: %w", pid, err)
	}
	defer windows.CloseHandle(process)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
		return "", fmt.Errorf("times of process %d: %w", pid, err)
	}
	start := int64(created.HighDateTime)<<32 | int64(created.LowDateTime)
	if start <= 0 || bound <= 0 {
		return "", fmt.Errorf("the age of process %d or of its connection is not known", pid)
	}
	if start > bound {
		return "", fmt.Errorf("process %d is younger than the connection", pid)
	}
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return "", fmt.Errorf("token of process %d: %w", pid, err)
	}
	defer token.Close()
	return tokenUser(token)
}

func tokenUser(token windows.Token) (string, error) {
	user, err := token.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("user of a token: %w", err)
	}
	sid := user.User.Sid.String()
	if sid == "" { // String has no error, and two empty ones would be equal
		return "", errors.New("the user of a token has no identifier")
	}
	return sid, nil
}
