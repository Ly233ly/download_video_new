package wechat

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// 代理的字节级上限（参考实现的同口径：头 64 KB、单次缓冲响应 16 MiB、
// 请求体 8 MiB）。超过缓冲上限的响应**流式转发**，不整体入内存（[01 §7.2]）。
const (
	maxHeaderBytes         = 64 << 10
	maxBufferedResponse    = 16 << 20
	maxBufferedRequestBody = 8 << 20
)

// errHeadTooLarge / errBodyTooLarge 是代理层的输入超限错误（一律按 4xx 应答）。
var (
	errHeadTooLarge = errors.New("请求头超出上限")
	errBodyTooLarge = errors.New("请求体超出上限")
)

// header 是一条请求/响应头。用有序切片而不是 map：原样转发时不得改变顺序与大小写
// （Outlook 式的头顺序重排会改变页面请求的指纹）。
type header struct {
	Name  string
	Value string
}

// requestHead 是一条已解析的 HTTP 请求头。
type requestHead struct {
	Method  string
	Target  string
	Proto   string
	Headers []header
}

// responseHead 是一条已解析的 HTTP 响应头。
type responseHead struct {
	Status  int
	Reason  string
	Proto   string
	Headers []header
}

// readHead 读取一行行直到空行（HTTP 头的结束），返回包含空行的原始头字节。
func readHead(reader *bufio.Reader, limit int) ([]byte, error) {
	buffer := bytes.Buffer{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && buffer.Len() > 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if len(line) > limit || buffer.Len()+len(line) > limit {
			return nil, errHeadTooLarge
		}
		buffer.WriteString(line)
		if line == "\r\n" || line == "\n" {
			return buffer.Bytes(), nil
		}
	}
}

// parseRequestHead 解析请求行与请求头。
func parseRequestHead(raw []byte) (requestHead, error) {
	lines := splitHeadLines(raw)
	if len(lines) == 0 {
		return requestHead{}, fmt.Errorf("请求头为空")
	}
	fields := strings.Fields(lines[0])
	if len(fields) < 3 {
		return requestHead{}, fmt.Errorf("请求行不合法")
	}
	head := requestHead{Method: strings.ToUpper(fields[0]), Target: fields[1], Proto: fields[2]}
	head.Headers = parseHeaderLines(lines[1:])
	return head, nil
}

// parseResponseHead 解析状态行与响应头。
func parseResponseHead(raw []byte) (responseHead, error) {
	lines := splitHeadLines(raw)
	if len(lines) == 0 {
		return responseHead{}, fmt.Errorf("响应头为空")
	}
	fields := strings.SplitN(lines[0], " ", 3)
	if len(fields) < 2 {
		return responseHead{}, fmt.Errorf("状态行不合法")
	}
	status, err := strconv.Atoi(strings.TrimSpace(fields[1]))
	if err != nil {
		return responseHead{}, fmt.Errorf("状态码不合法")
	}
	head := responseHead{Proto: fields[0], Status: status}
	if len(fields) == 3 {
		head.Reason = fields[2]
	}
	head.Headers = parseHeaderLines(lines[1:])
	return head, nil
}

func splitHeadLines(raw []byte) []string {
	text := string(raw)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func parseHeaderLines(lines []string) []header {
	headers := make([]header, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		headers = append(headers, header{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value)})
	}
	return headers
}

// headerValue 按名字（大小写不敏感）取头值。
func headerValue(headers []header, name string) string {
	for _, item := range headers {
		if strings.EqualFold(item.Name, name) {
			return item.Value
		}
	}
	return ""
}

// requestHeaders 把请求头转成 map（只用于上报的会话头白名单）。
func requestHeaders(head requestHead) map[string]string {
	values := make(map[string]string, len(head.Headers))
	for _, item := range head.Headers {
		values[item.Name] = item.Value
	}
	return values
}

// contentLength 取 Content-Length（缺失或非法返回 0）。
func contentLength(headers []header) int64 {
	raw := strings.TrimSpace(headerValue(headers, "Content-Length"))
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func isChunked(headers []header) bool {
	return strings.Contains(strings.ToLower(headerValue(headers, "Transfer-Encoding")), "chunked")
}

// readBody 按 Content-Length 或 chunked 读取请求体，超过 limit 返回 errBodyTooLarge。
func readBody(reader *bufio.Reader, headers []header, limit int64) ([]byte, error) {
	if isChunked(headers) {
		return readChunkedBody(reader, limit)
	}
	length := contentLength(headers)
	if length <= 0 {
		return nil, nil
	}
	if length > limit {
		return nil, errBodyTooLarge
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	return body, nil
}

// readBoundedBody 读取**不超过** limit 的请求体，并单独报告是否超限。
//
// 与 readBody 的差别：超限时也要把连接读干净再应答，否则客户端会看到 RST 而不是
// 那个 413（[06 §4.1] 的「长度上限」行要求"超限拒绝，不截断"）。
func readBoundedBody(reader *bufio.Reader, headers []header, limit int64) ([]byte, bool, error) {
	if isChunked(headers) {
		body, err := readChunkedBody(reader, limit)
		if errors.Is(err, errBodyTooLarge) {
			return nil, true, nil
		}
		return body, false, err
	}
	length := contentLength(headers)
	if length <= 0 {
		return nil, false, nil
	}
	if length > limit {
		return nil, true, nil
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, false, err
	}
	return body, false, nil
}

func readChunkedBody(reader *bufio.Reader, limit int64) ([]byte, error) {
	buffer := bytes.Buffer{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		sizeText := strings.TrimSpace(line)
		if index := strings.IndexByte(sizeText, ';'); index >= 0 {
			sizeText = sizeText[:index]
		}
		size, err := strconv.ParseInt(sizeText, 16, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("分块长度不合法")
		}
		if size == 0 {
			// 吃掉 trailer 直到空行。
			for {
				trailer, err := reader.ReadString('\n')
				if err != nil {
					return buffer.Bytes(), nil
				}
				if trailer == "\r\n" || trailer == "\n" {
					return buffer.Bytes(), nil
				}
			}
		}
		if int64(buffer.Len())+size > limit {
			return nil, errBodyTooLarge
		}
		chunk := make([]byte, size)
		if _, err := io.ReadFull(reader, chunk); err != nil {
			return nil, err
		}
		buffer.Write(chunk)
		if _, err := reader.ReadString('\n'); err != nil {
			return nil, err
		}
	}
}

// writeSimpleResponse 写一条纯文本应答（错误路径用；不含任何秘密）。
func writeSimpleResponse(writer io.Writer, status int, contentType, message string) {
	body := []byte(message)
	head := "HTTP/1.1 " + strconv.Itoa(status) + " " + statusText(status) + "\r\n" +
		"Content-Type: " + contentType + "\r\n" +
		"Cache-Control: no-store\r\n" +
		"Connection: close\r\n" +
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n"
	_, _ = io.WriteString(writer, head)
	_, _ = writer.Write(body)
}

// writeResponse 写一条完整应答（带 Content-Length，连接随后关闭）。
func writeResponse(writer io.Writer, status int, contentType string, body []byte) {
	head := "HTTP/1.1 " + strconv.Itoa(status) + " " + statusText(status) + "\r\n" +
		"Content-Type: " + contentType + "\r\n" +
		"Cache-Control: no-store\r\n" +
		"Connection: close\r\n" +
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n"
	_, _ = io.WriteString(writer, head)
	_, _ = writer.Write(body)
}

func statusText(status int) string {
	switch status {
	case 200:
		return "OK"
	case 400:
		return "Bad Request"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 405:
		return "Method Not Allowed"
	case 409:
		return "Conflict"
	case 413:
		return "Payload Too Large"
	case 502:
		return "Bad Gateway"
	case 504:
		return "Gateway Timeout"
	default:
		return "Internal Server Error"
	}
}

// originForm 把代理形式的请求目标整理成源站路径（去掉 absolute-form 的 scheme/host）。
func originForm(target string) string {
	lowered := strings.ToLower(target)
	for _, prefix := range []string{"http://", "https://"} {
		if !strings.HasPrefix(lowered, prefix) {
			continue
		}
		rest := target[len(prefix):]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			return rest[slash:]
		}
		return "/"
	}
	if strings.HasPrefix(target, "/") {
		return target
	}
	return "/" + target
}

// copyStream 双向拷贝，任一方向结束即返回（调用方负责关闭两端）。
func copyStream(left, right io.ReadWriter) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(right, left)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(left, right)
		done <- struct{}{}
	}()
	<-done
}
