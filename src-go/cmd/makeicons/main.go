// RustCode-Server :: cmd/makeicons
// 由主图生成 vscweb 的全部品牌图标（纯标准库，无 Python / Pillow）。
//
// 用法（项目根目录）：dist/rustcode-icons
// 输入：vscweb/rustcode/brand/logo-master.png（正方形 PNG）
// 输出：vscweb/code-512.png、vscweb/code-192.png、vscweb/favicon.ico（PNG 压缩条目，多尺寸）
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
)

var icoSizes = []int{16, 32, 48, 64, 128, 256}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "[icons][错误] %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := projectRoot()
	if err != nil {
		return err
	}

	masterPath := filepath.Join(root, "vscweb", "rustcode", "brand", "logo-master.png")
	f, err := os.Open(masterPath)
	if err != nil {
		return fmt.Errorf("打开主图失败 %s: %w", masterPath, err)
	}
	src, err := png.Decode(f)
	f.Close()
	if err != nil {
		return fmt.Errorf("解码主图失败: %w", err)
	}

	b := src.Bounds()
	if b.Dx() != b.Dy() {
		return fmt.Errorf("主图必须是正方形，当前 %dx%d", b.Dx(), b.Dy())
	}
	if b.Dx() < 512 {
		fmt.Printf("[icons] 警告：主图仅 %dx%d，放大到 512 会变模糊\n", b.Dx(), b.Dy())
	}

	web := filepath.Join(root, "vscweb")

	if err := writeResizedPNG(src, 512, filepath.Join(web, "code-512.png")); err != nil {
		return err
	}
	if err := writeResizedPNG(src, 192, filepath.Join(web, "code-192.png")); err != nil {
		return err
	}
	if err := writeICO(src, filepath.Join(web, "favicon.ico")); err != nil {
		return err
	}

	for _, name := range []string{"code-512.png", "code-192.png", "favicon.ico"} {
		p := filepath.Join(web, name)
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		fmt.Printf("[icons] 已生成 %s  %d 字节\n", rel, st.Size())
	}
	return nil
}

func writeResizedPNG(src image.Image, size int, path string) error {
	img := resize(src, size)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return fmt.Errorf("编码 PNG 失败: %w", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", path, err)
	}
	return nil
}

// writeICO 生成 ICO 容器，每个尺寸用 PNG 压缩载荷（Vista 起广泛支持，浏览器均可识别）。
func writeICO(src image.Image, path string) error {
	type entry struct {
		size int
		data []byte
	}
	entries := make([]entry, 0, len(icoSizes))

	for _, size := range icoSizes {
		img := resize(src, size)
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, img); err != nil {
			return fmt.Errorf("编码 %dx%d PNG 失败: %w", size, size, err)
		}
		entries = append(entries, entry{size: size, data: buf.Bytes()})
	}

	var out bytes.Buffer
	// ICONDIR
	binary.Write(&out, binary.LittleEndian, uint16(0)) // reserved
	binary.Write(&out, binary.LittleEndian, uint16(1)) // type=icon
	binary.Write(&out, binary.LittleEndian, uint16(len(entries)))

	offset := 6 + 16*len(entries)
	for _, e := range entries {
		dim := byte(e.size)
		if e.size >= 256 {
			dim = 0 // 0 表示 256
		}
		out.WriteByte(dim)                                           // width
		out.WriteByte(dim)                                           // height
		out.WriteByte(0)                                             // color count
		out.WriteByte(0)                                             // reserved
		binary.Write(&out, binary.LittleEndian, uint16(1))           // planes
		binary.Write(&out, binary.LittleEndian, uint16(32))          // bit count
		binary.Write(&out, binary.LittleEndian, uint32(len(e.data))) // bytes in resource
		binary.Write(&out, binary.LittleEndian, uint32(offset))      // offset
		offset += len(e.data)
	}
	for _, e := range entries {
		out.Write(e.data)
	}

	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", path, err)
	}
	return nil
}

// resize 用区域平均（box filter）做高质量缩小，纯标准库实现。
func resize(src image.Image, size int) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))

	scaleX := float64(sw) / float64(size)
	scaleY := float64(sh) / float64(size)

	for dy := 0; dy < size; dy++ {
		y0 := sb.Min.Y + int(float64(dy)*scaleY)
		y1 := sb.Min.Y + int(float64(dy+1)*scaleY)
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > sb.Max.Y {
			y1 = sb.Max.Y
		}
		for dx := 0; dx < size; dx++ {
			x0 := sb.Min.X + int(float64(dx)*scaleX)
			x1 := sb.Min.X + int(float64(dx+1)*scaleX)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > sb.Max.X {
				x1 = sb.Max.X
			}

			var sr, sg, sb2, sa, n uint64
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					r, g, bl, a := src.At(x, y).RGBA() // 16bit 预乘
					sr += uint64(r)
					sg += uint64(g)
					sb2 += uint64(bl)
					sa += uint64(a)
					n++
				}
			}
			if n == 0 {
				continue
			}
			// 转回 8bit 非预乘 NRGBA
			a := sa / n
			var r8, g8, b8 uint8
			if a > 0 {
				r8 = uint8((sr / n) * 0xFFFF / a >> 8)
				g8 = uint8((sg / n) * 0xFFFF / a >> 8)
				b8 = uint8((sb2 / n) * 0xFFFF / a >> 8)
			}
			i := dst.PixOffset(dx, dy)
			dst.Pix[i+0] = r8
			dst.Pix[i+1] = g8
			dst.Pix[i+2] = b8
			dst.Pix[i+3] = uint8(a >> 8)
		}
	}
	return dst
}

func projectRoot() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	for i := 0; i < 4; i++ {
		if isRoot(dir) {
			return dir, nil
		}
		dir = filepath.Dir(dir)
	}
	if wd, err := os.Getwd(); err == nil && isRoot(wd) {
		return wd, nil
	}
	return "", fmt.Errorf("无法定位项目根目录")
}

func isRoot(dir string) bool {
	if st, err := os.Stat(filepath.Join(dir, "vscweb")); err != nil || !st.IsDir() {
		return false
	}
	if st, err := os.Stat(filepath.Join(dir, "config", "rustcode.json")); err != nil || st.IsDir() {
		return false
	}
	return true
}
