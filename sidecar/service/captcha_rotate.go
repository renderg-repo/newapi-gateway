package service

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io/fs"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

const (
	// CaptchaTypeDigit 传统数字图形验证码
	CaptchaTypeDigit = "digit"
	// CaptchaTypeRotate 图片旋转对齐验证码
	CaptchaTypeRotate = "rotate"

	rotateAnswerPrefix = "rot:"
	rotateOutputSize   = 220
	rotateMinAngle     = 45
	rotateMaxAngle     = 315
	rotateToleranceDeg = 15
	rotateJPEGQuality  = 82
)

//go:embed captcha_assets/*.jpg
var rotateCaptchaAssetsFS embed.FS

var (
	rotateAssetsOnce sync.Once
	rotateAssets     []*image.RGBA
	rotateAssetsErr  error
)

func loadRotateCaptchaAssets() ([]*image.RGBA, error) {
	rotateAssetsOnce.Do(func() {
		entries, err := fs.Glob(rotateCaptchaAssetsFS, "captcha_assets/*.jpg")
		if err != nil {
			rotateAssetsErr = err
			return
		}
		sort.Strings(entries)
		if len(entries) == 0 {
			rotateAssetsErr = errors.New("no embedded rotate captcha assets found")
			return
		}
		loaded := make([]*image.RGBA, 0, len(entries))
		for _, name := range entries {
			data, err := rotateCaptchaAssetsFS.ReadFile(name)
			if err != nil {
				rotateAssetsErr = err
				return
			}
			img, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				rotateAssetsErr = fmt.Errorf("decode %s: %w", name, err)
				return
			}
			b := img.Bounds()
			rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			for y := 0; y < b.Dy(); y++ {
				for x := 0; x < b.Dx(); x++ {
					rgba.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
				}
			}
			loaded = append(loaded, rgba)
		}
		rotateAssets = loaded
	})
	return rotateAssets, rotateAssetsErr
}

func cryptoRandInt(max int) (int, error) {
	if max <= 1 {
		return 0, nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()), nil
}

func generateCaptchaID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// renderRotatedCaptcha 将 320x320 正向源图逆时针旋转 targetAngle 度后裁出 220x220 满画幅 JPEG。
// 前端通过 CSS transform: rotate(+targetAngle deg) 顺时针旋转同等角度即可摆正；
// 因 220*sqrt(2) ≈ 311 < 320，四角均为真实图像像素、无黑边泄密。
func renderRotatedCaptcha(src *image.RGBA, targetAngle int) (string, error) {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	cx := float64(sw) / 2.0
	cy := float64(sh) / 2.0

	// 轻微随机扰动（亮度 ±4%、缩放 1.00~1.04、偏移 ±2px）防止固定图库被哈希查表破解
	brightStep, err := cryptoRandInt(9) // 0..8 -> -4%..+4%
	if err != nil {
		return "", err
	}
	scaleStep, err := cryptoRandInt(5) // 0..4 -> 1.00..1.04
	if err != nil {
		return "", err
	}
	shiftXStep, err := cryptoRandInt(5) // 0..4 -> -2..+2
	if err != nil {
		return "", err
	}
	shiftYStep, err := cryptoRandInt(5) // 0..4 -> -2..+2
	if err != nil {
		return "", err
	}

	gain := 0.96 + float64(brightStep)*0.01
	invScale := 1.0 / (1.0 + float64(scaleStep)*0.01)
	shiftX := float64(shiftXStep - 2)
	shiftY := float64(shiftYStep - 2)

	rad := float64(targetAngle) * math.Pi / 180.0
	cosT := math.Cos(rad)
	sinT := math.Sin(rad)

	dst := image.NewRGBA(image.Rect(0, 0, rotateOutputSize, rotateOutputSize))
	half := float64(rotateOutputSize) / 2.0
	maxX := sw - 1
	maxY := sh - 1
	srcPix := src.Pix
	srcStride := src.Stride
	dstPix := dst.Pix
	dstStride := dst.Stride

	clampByte := func(v float64) uint8 {
		if v <= 0 {
			return 0
		}
		if v >= 255 {
			return 255
		}
		return uint8(v + 0.5)
	}

	for y := 0; y < rotateOutputSize; y++ {
		dy := float64(y) + 0.5 - half
		rowOff := y * dstStride
		for x := 0; x < rotateOutputSize; x++ {
			dx := float64(x) + 0.5 - half
			// 逆映射：输出图逆时针旋转 targetAngle 度 -> 从源图顺时针位置采样
			sx := (dx*cosT-dy*sinT)*invScale + cx + shiftX - 0.5
			sy := (dx*sinT+dy*cosT)*invScale + cy + shiftY - 0.5

			if sx < 0 {
				sx = 0
			} else if sx > float64(maxX) {
				sx = float64(maxX)
			}
			if sy < 0 {
				sy = 0
			} else if sy > float64(maxY) {
				sy = float64(maxY)
			}

			x0 := int(sx)
			y0 := int(sy)
			x1 := x0 + 1
			if x1 > maxX {
				x1 = maxX
			}
			y1 := y0 + 1
			if y1 > maxY {
				y1 = maxY
			}
			fx := sx - float64(x0)
			fy := sy - float64(y0)
			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			i00 := y0*srcStride + x0*4
			i10 := y0*srcStride + x1*4
			i01 := y1*srcStride + x0*4
			i11 := y1*srcStride + x1*4

			r := (float64(srcPix[i00])*w00 + float64(srcPix[i10])*w10 + float64(srcPix[i01])*w01 + float64(srcPix[i11])*w11) * gain
			g := (float64(srcPix[i00+1])*w00 + float64(srcPix[i10+1])*w10 + float64(srcPix[i01+1])*w01 + float64(srcPix[i11+1])*w11) * gain
			b := (float64(srcPix[i00+2])*w00 + float64(srcPix[i10+2])*w10 + float64(srcPix[i01+2])*w01 + float64(srcPix[i11+2])*w11) * gain

			di := rowOff + x*4
			dstPix[di] = clampByte(r)
			dstPix[di+1] = clampByte(g)
			dstPix[di+2] = clampByte(b)
			dstPix[di+3] = 255
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: rotateJPEGQuality}); err != nil {
		return "", err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// GenerateRotateCaptcha 生成图片旋转对齐验证码
func GenerateRotateCaptcha() (*CaptchaResponse, error) {
	assets, err := loadRotateCaptchaAssets()
	if err != nil {
		return nil, err
	}
	idx, err := cryptoRandInt(len(assets))
	if err != nil {
		return nil, err
	}
	angleSpan := rotateMaxAngle - rotateMinAngle + 1
	angleOffset, err := cryptoRandInt(angleSpan)
	if err != nil {
		return nil, err
	}
	targetAngle := rotateMinAngle + angleOffset

	imgData, err := renderRotatedCaptcha(assets[idx], targetAngle)
	if err != nil {
		return nil, err
	}
	id, err := generateCaptchaID()
	if err != nil {
		return nil, err
	}

	storedAnswer := fmt.Sprintf("%s%d", rotateAnswerPrefix, targetAngle)
	if err := memStore.Set(id, storedAnswer); err != nil {
		return nil, err
	}
	if common.RedisEnabled && common.RDB != nil {
		key := CaptchaRedisPrefix + id
		_ = common.RedisSet(key, storedAnswer, CaptchaExpiration)
	}

	return &CaptchaResponse{
		CaptchaId:   id,
		CaptchaType: CaptchaTypeRotate,
		ImageData:   imgData,
	}, nil
}

// verifyRotateAnswer 判断提交角度是否在环形 ±rotateToleranceDeg 容差内
func verifyRotateAnswer(expectedStored, actual string) bool {
	if !strings.HasPrefix(expectedStored, rotateAnswerPrefix) {
		return false
	}
	targetStr := strings.TrimPrefix(expectedStored, rotateAnswerPrefix)
	targetDeg, err := strconv.Atoi(targetStr)
	if err != nil {
		return false
	}

	trimmed := strings.TrimSpace(actual)
	if trimmed == "" || len(trimmed) > 16 {
		return false
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return false
	}

	actualDeg := int(math.Round(parsed))
	normTarget := ((targetDeg % 360) + 360) % 360
	normActual := ((actualDeg % 360) + 360) % 360

	diff := normActual - normTarget
	if diff < 0 {
		diff = -diff
	}
	if diff > 180 {
		diff = 360 - diff
	}
	return diff <= rotateToleranceDeg
}
