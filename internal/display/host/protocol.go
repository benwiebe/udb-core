// Package host connects Core to a display driver over an inherited socket.
package host

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/benwiebe/udb-core/internal/display/device"
)

const (
	socketFD         = 3
	CoreArgument     = "--internal-display-socket"
	Version          = 2
	maxPixels        = 1024 * 1024
	maxControl       = 4096
	startupTimeout   = 15 * time.Second
	operationTimeout = 3 * time.Second
)

// The launcher consumes this byte before handing the socket to the worker.
// Closing the socket without a byte means no worker is needed.
const launchRequest byte = 'H'

const (
	statusOK byte = iota
	statusError
	statusNeedsElevation
)

// ErrNeedsElevation is sent before a restricted driver touches hardware.
var ErrNeedsElevation = errors.New("display driver requires elevated startup")

func RequestWorker(conn net.Conn) error {
	if err := conn.SetWriteDeadline(time.Now().Add(startupTimeout)); err != nil {
		return err
	}
	_, err := conn.Write([]byte{launchRequest})
	return err
}

func WorkerRequested(r io.Reader) (bool, error) {
	var request [1]byte
	if _, err := io.ReadFull(r, request[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		return false, err
	}
	if request[0] != launchRequest {
		return false, errors.New("invalid display host launch request; check that both executables are from the same build")
	}
	return true, nil
}

const (
	opOpen byte = iota + 1
	opFrame
	opBrightness
	opSleep
	opWake
	opClose
)

type openRequest struct {
	Version      int
	Display      device.Config
	PrepareSleep bool
}

type capabilities struct {
	Width, Height     int
	Sleep, Brightness bool
}

func InheritedSocket() (net.Conn, error) {
	file := os.NewFile(socketFD, "display socket")
	if file == nil {
		return nil, errors.New("missing display socket")
	}
	defer file.Close()
	conn, err := net.FileConn(file)
	if err != nil {
		return nil, fmt.Errorf("open inherited display socket: %w", err)
	}
	if _, ok := conn.(*net.UnixConn); !ok {
		conn.Close()
		return nil, errors.New("display socket must be a Unix socket")
	}
	return conn, nil
}

func pixelCount(w, h int) (int, error) {
	if w < 1 || h < 1 || w > maxPixels/h {
		return 0, fmt.Errorf("invalid display dimensions %dx%d", w, h)
	}
	return w * h, nil
}

func readHeader(r io.Reader, limit int) (byte, int, error) {
	var opcode [1]byte
	if _, err := io.ReadFull(r, opcode[:]); err != nil {
		return 0, 0, err
	}
	return readLength(opcode[0], r, limit)
}

func readLength(op byte, r io.Reader, limit int) (byte, int, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return 0, 0, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length > uint32(limit) {
		return 0, 0, fmt.Errorf("display message too large: %d bytes", length)
	}
	return op, int(length), nil
}

func writeMessage(w io.Writer, op byte, data []byte) error {
	var header [5]byte
	header[0] = op
	binary.BigEndian.PutUint32(header[1:], uint32(len(data)))
	n, err := w.Write(header[:])
	if err != nil {
		return err
	}
	if n != len(header) {
		return io.ErrShortWrite
	}
	if len(data) == 0 {
		return nil
	}
	n, err = w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func reply(w io.Writer, err error, data []byte) error {
	if err == nil {
		return writeMessage(w, statusOK, data)
	}
	if errors.Is(err, ErrNeedsElevation) {
		return writeMessage(w, statusNeedsElevation, nil)
	}
	message := err.Error()
	return writeMessage(w, statusError, []byte(message[:min(len(message), maxControl)]))
}

func driverError(name string, op byte, err error) error {
	return fmt.Errorf("display %q %s: %w", name, operationName(op), err)
}

func operationName(op byte) string {
	switch op {
	case opOpen:
		return "open"
	case opFrame:
		return "render"
	case opBrightness:
		return "set brightness"
	case opSleep:
		return "sleep"
	case opWake:
		return "wake"
	case opClose:
		return "close"
	default:
		return "operation " + strconv.Itoa(int(op))
	}
}
