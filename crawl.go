package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"
)

type sprite [16][32]byte

func frame(n int) sprite {
	var p sprite
	t := float64(n%12) * math.Pi / 6
	dot := func(x, y float64, c byte) { p[int(math.RoundToEven(y))][int(math.RoundToEven(x))] = c }
	line := func(x, y, a, b float64, c byte) {
		for i := 0.; i <= 12; i++ {
			dot(x+(a-x)*i/12, y+(b-y)*i/12, c)
		}
	}
	mid := func(x float64) float64 { return 7.5 + .81*math.Sin(t+(x-16)*.32) }
	stripe := func(x, y float64, r int, c byte) {
		for j := -r; j <= r; j++ {
			color := c
			if c == 1 && j == -r {
				color = 3
			} else if c == 1 && j == r {
				color = 2
			}
			dot(x, y+float64(j), color)
		}
	}
	for i, r := range []int{0, 0, 1, 1, 1, 2, 2, 2, 2, 1, 1, 1} {
		x := float64(i)
		stripe(x, mid(12)+(12-x)*.30*math.Sin(t-.36*x+3.1), r, []byte{5, 5, 4, 1, 1, 4, 4, 1, 1, 4, 4, 1}[i])
	}
	// Opposite feet move together, half a cycle apart from the other pair.
	for _, d := range []float64{-1, 1} {
		x := 17.5 + d*4.5
		for _, side := range []float64{-1, 1} {
			phase := t
			if d*side < 0 {
				phase += math.Pi
			}
			step := 2 * math.Cos(phase)
			fx, fy := x+1+step, 7.5+side*(6.1-.85*max(0, math.Sin(phase)))
			ex, ey := x-d*1.6+step*.48, mid(x)+side*3.6
			line(x, mid(x)+side, ex, ey, 2)
			line(ex, ey, fx, fy, 1)
			dot(fx-1, fy+side, 6)
			dot(fx+1, fy+side, 6)
			dot(fx+2, fy, 6)
			dot(fx, fy, 3)
		}
	}
	for i, r := range []int{1, 1, 2, 2, 2, 3, 3, 3, 3, 2, 2, 2, 1, 1} {
		x := float64(i + 11)
		stripe(x, mid(x), r, 1)
	}
	for _, spot := range [][2]float64{{12, 0}, {14, -1}, {15, 1}, {17, -2}, {17, -1}, {18, 1}, {19, 1}, {20, -1}, {22, 0}} {
		dot(spot[0], mid(spot[0])+spot[1], 4)
	}
	for j, row := range []string{"..3373.", "1341783", "14111111", "11111113", "11111113", "14111111", "1241782", "..2272."} {
		for i, c := range row {
			if c != '.' {
				p[4+j+int(math.Round(.6*math.Sin(t+2.6)))][24+i] = byte(c - '0')
			}
		}
	}
	return p
}

func render(p sprite, offset, width int) string {
	palette := []string{"", "255;191;16", "255;136;0", "255;232;117", "85;36;114", "198;152;255", "137;255;186", "25;18;45", "255;247;218"}
	var out strings.Builder
	color := func(n int, c byte) {
		if c == 0 {
			fmt.Fprintf(&out, "\x1b[%dm", n+1)
		} else {
			fmt.Fprintf(&out, "\x1b[%d;2;%sm", n, palette[c])
		}
	}
	out.WriteString("\x1b[7A\r")
	for y := 0; y < 16; y += 2 {
		if y > 0 {
			out.WriteString("\r\n")
		}
		out.WriteString("\x1b[2K" + strings.Repeat(" ", max(0, offset)))
		for x := max(-offset, 0); x < min(32, width-offset); x++ {
			color(38, p[y][x])
			color(48, p[y+1][x])
			if p[y][x] == 0 {
				out.WriteByte(' ')
			} else {
				out.WriteString("▀")
			}
		}
		out.WriteString("\x1b[0m")
	}
	return out.String()
}

func crawl() error {
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return errors.New("run crawl in an interactive terminal")
	}
	cols, _ := strconv.Atoi(os.Getenv("COLUMNS"))
	rows, _ := strconv.Atoi(os.Getenv("LINES"))
	size := exec.Command("stty", "size")
	size.Stdin = os.Stdout
	if data, err := size.Output(); err == nil {
		fmt.Sscan(string(data), &rows, &cols)
	}
	if cols <= 0 || cols > 4096 {
		cols = 80
	}
	if cols < 34 || (rows > 0 && rows < 10) {
		return errors.New("use a terminal at least 34 columns by 10 rows")
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	defer signal.Stop(stop)
	fmt.Print("\x1b[?25l" + strings.Repeat("\n", 7))
	defer fmt.Println("\x1b[0m\x1b[?25h")
	for i := 0; i < cols+32; i++ {
		fmt.Print(render(frame(i), i-32, cols-1))
		select {
		case <-stop:
			return nil
		case <-time.After(65 * time.Millisecond):
		}
	}
	return nil
}
