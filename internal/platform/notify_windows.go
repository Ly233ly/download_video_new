//go:build windows

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"git.sr.ht/~jackmordaunt/go-toast/v2"
	"golang.org/x/sys/windows/registry"
)

const (
	// notifyAUMIDKey 是本程序的 AUMID 在注册表里的位置。
	//
	// 用 HKCU 而不是 HKLM：写 HKLM 需要管理员权限，普通用户跑起来会直接失败。
	notifyAUMIDKey = "SOFTWARE\\Classes\\AppUserModelId\\" + NotifyAppID

	// notifyTimeout 是单条通知从发出到拿到结果的等待上限。
	notifyTimeout = 15 * time.Second
)

var (
	// notifyRegisterMu 保护 notifyRegistered：注册成功一次就够，失败则下次再试。
	//
	// 刻意**不缓存失败**（复核发现）：注册表偶发被别的进程占住时，一次瞬时失败
	// 不该让整个进程生命周期内的通知全部失效。通知本身很稀疏（几条/分钟），
	// 失败后重试一次注册表的代价可以忽略。
	notifyRegisterMu sync.Mutex
	notifyRegistered bool
)

// sendNotification 是 Windows 平台的实现：注册应用身份 → 交给常驻线程推送。
func sendNotification(title, message, folder string) error {
	if err := registerNotifyApp(); err != nil {
		return err
	}

	req := notifyRequest{
		title:   title,
		message: message,
		folder:  folder,
		// 带缓冲：常驻线程推送完就返回，不会因为调用方超时走了而卡住。
		result: make(chan error, 1),
	}

	worker := notifyWorker()
	timer := time.NewTimer(notifyTimeout)
	defer timer.Stop()

	select {
	case worker <- req:
	case <-timer.C:
		return fmt.Errorf("系统通知发送超时")
	}

	select {
	case err := <-req.result:
		return err
	case <-timer.C:
		return fmt.Errorf("系统通知发送超时")
	}
}

// registerNotifyApp 惰性注册通知的应用身份（第一次调用时真正写注册表）。
//
// 不在包 init() 里做：注册表是用户系统状态，单元测试与其它平台的构建都不该
// 碰到它；真要注册也该等到用户真的要用通知的时候。
func registerNotifyApp() error {
	notifyRegisterMu.Lock()
	defer notifyRegisterMu.Unlock()
	if notifyRegistered {
		return nil
	}
	if err := registerNotifyAppOnce(); err != nil {
		return err
	}
	notifyRegistered = true
	return nil
}

// registerNotifyAppOnce 真正写注册表。
//
// 顺序不能反：先自己写 DisplayName/IconUri，再调 toast.SetAppData。
// go-toast 的 SetAppData 会把 AppID 原样写成 DisplayName，而它的写入函数
// 遇到**已存在的非空值会直接跳过**——先写中文名，SetAppData 就会跳过 DisplayName，
// 中文名得以保留；反过来则永远只能看到 "LiudiDownloader.Desktop"。
func registerNotifyAppOnce() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("读取程序路径失败，无法注册通知图标：%w", err)
	}

	key, _, err := registry.CreateKey(registry.CURRENT_USER, notifyAUMIDKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开通知应用注册表失败：%w", err)
	}
	defer func() { _ = key.Close() }()

	if err := key.SetStringValue("DisplayName", NotifyDisplayName); err != nil {
		return fmt.Errorf("写入通知应用名失败：%w", err)
	}
	// IconUri 指向当前 exe：Windows 会从 exe 里取图标当通知左侧的 logo。
	if err := key.SetStringValue("IconUri", exe); err != nil {
		return fmt.Errorf("写入通知图标路径失败：%w", err)
	}

	// SetAppData 补上 CustomActivator，并让 PowerShell 回退路径拿到正确的 AUMID
	//（回退脚本用的是库内部保存的 AppID，不调用它会退化成 "Windows App"）。
	if err := toast.SetAppData(toast.AppData{AppID: NotifyAppID}); err != nil {
		return fmt.Errorf("注册通知应用信息失败：%w", err)
	}
	return nil
}

// notifyRequest 是一次通知请求。
type notifyRequest struct {
	title   string
	message string
	folder  string
	result  chan error
}

var (
	notifyWorkerOnce sync.Once
	notifyWorkerCh   chan notifyRequest
)

// notifyWorker 返回常驻通知线程的请求通道。
//
// 必须把推送钉在固定 OS 线程上：go-toast 用一个进程级 atomic.Bool 保证
// ole.RoInitialize 只调用一次，而 COM 初始化是**线程级**的——goroutine 会在
// OS 线程之间漂移，后续 Push 落到没初始化过 COM 的线程上就会失败。
// 这里用 runtime.LockOSThread 把常驻 goroutine 钉死，再用 channel 串行化请求，
// 保证所有 Push 都发生在同一个已初始化的线程上。
func notifyWorker() chan notifyRequest {
	notifyWorkerOnce.Do(func() {
		ch := make(chan notifyRequest)
		notifyWorkerCh = ch
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			for req := range ch {
				req.result <- pushNotificationSafely(req.title, req.message, req.folder)
			}
		}()
	})
	return notifyWorkerCh
}

// pushNotificationSafely 执行一次推送，并把 panic 转成错误。
//
// 不能让 panic 打死常驻线程：线程一旦退出，后续所有通知都会卡在超时上。
func pushNotificationSafely(title, message, folder string) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("系统通知发送失败：%v", v)
		}
	}()
	return pushNotification(title, message, folder)
}

// pushNotification 组装并推送一条 toast。
func pushNotification(title, message, folder string) error {
	n := toast.Notification{
		AppID: NotifyAppID,
		Title: sanitizeCDATA(title),
		Body:  sanitizeCDATA(message),
		// 不带内联图标：exe/ico 作为 toast 图片在部分 Windows 版本上会解析失败，
		// 通知左侧的图标交给 AUMID 的 IconUri 提供。
		Icon: "",
		// 有目标目录时用 protocol 激活：Windows 直接 ShellExecute 打开该目录，
		// 不经过本进程，因此不需要常驻的激活回调。
		// 不用 toast.SetActivationCallback：那要本进程一直活着等回调；
		// 也不设 ActivationExe：那会注册一个我们没有实现的 COM LocalServer32。
		ActivationType: toast.Protocol,
	}

	if uri, err := notificationActivationURI(folder); err != nil {
		return err
	} else if uri != "" {
		// 模板里的 launch 属性是裸插入，必须自己转义。
		n.ActivationArguments = escapeXMLAttr(uri)
	}

	// Duration/Audio 保持库默认（short + 系统默认提示音）。
	//
	// 注意 Push 返回错误不一定意味着没弹出来：COM 调用失败时库会用 PowerShell
	// 脚本再弹一次，但仍然把 COM 的错误返回给调用方（见 Notify 的注释）。
	return n.Push()
}

// notificationActivationURI 把目标目录转成 file:// URI；目录为空时返回空串。
func notificationActivationURI(folder string) (string, error) {
	trimmed := strings.TrimSpace(folder)
	if trimmed == "" {
		return "", nil
	}
	// 相对路径先转绝对：通知的点击目标必须是确定的目录。
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析通知目标路径失败")
	}
	uri, err := fileURI(abs)
	if err != nil {
		return "", err
	}
	return uri, nil
}
