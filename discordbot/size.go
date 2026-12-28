package main

import (
	"fmt"
	"strconv"
	"strings"
)

type sizeReq struct {
	W, H int // resizex and resizey, 0 if not given
	Max  int // longest side allowed for this request
}

// parseSize reads resizex:N, resizey:N and maxside:N, limited by the role.
func parseSize(content string, roleMax int) (sizeReq, error) {
	req := sizeReq{Max: roleMax}
	for _, word := range strings.Fields(content) {
		key, value, found := strings.Cut(strings.ToLower(word), ":")
		if !found || (key != "resizex" && key != "resizey" && key != "maxside") {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > roleMax {
			return req, fmt.Errorf("%s must be a number from 1 to %d, like %s:%d", key, roleMax, key, min(64, roleMax))
		}
		switch key {
		case "resizex":
			req.W = n
		case "resizey":
			req.H = n
		case "maxside":
			req.Max = n
		}
	}
	if req.W > req.Max || req.H > req.Max {
		return req, fmt.Errorf("resizex and resizey can't be bigger than maxside (%d)", req.Max)
	}
	return req, nil
}

// dims returns the grid size for a source image of srcW by srcH pixels.
func (r sizeReq) dims(srcW, srcH int) (int, int) {
	w, h := r.W, r.H
	switch {
	case w > 0 && h > 0: // exactly as asked, may stretch
		return w, h
	case w > 0: // height follows the image's shape
		h = max(srcH*w/srcW, 1)
		if h > r.Max {
			w, h = max(w*r.Max/h, 1), r.Max
		}
	case h > 0:
		w = max(srcW*h/srcH, 1)
		if w > r.Max {
			w, h = r.Max, max(h*r.Max/w, 1)
		}
	default: // only shrink
		long := max(srcW, srcH)
		size := min(long, r.Max)
		w, h = max(srcW*size/long, 1), max(srcH*size/long, 1)
	}
	return w, h
}
