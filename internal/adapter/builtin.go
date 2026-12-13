package adapter

import (
	"fmt"
	"sort"
)

// BuiltinProcessor 是一个内置处理器的最小声明（[14 §6.2]、契约 A-109）。
//
// 桌面端不引入 Go 插件机制（[ADR-002]），确需 Go 代码的站点走
// `resolve.engine: "builtin"` + `resolve.builtin: "<name>"`，代码放
// `internal/adapter/<name>.go`。这里登记的就是"名字 → 那个处理器"的对应关系：
//
//   - `Name` 是 `adapter.json` 里 `resolve.builtin` 的取值；
//   - `AdapterID` 是唯一允许声明它的适配器目录（A-109：不允许存在没有对应适配器目录的
//     内置处理器，也不允许两个适配器共用一个处理器名）；
//   - `Summary` 是给人看的说明，界面展示名仍取 `adapter.json` 的 `name`。
//
// **处理器不参与下载路径选择**（A-118）：P1~P6 的判定只看页面地址与声明，
// 不看这里注册了什么。`resolve.builtin` 指向的处理器只承担它自己那一步的工作
// （视频号甚至连解析都不做——媒体地址来自捕获会话）。
//
// 域名、选择器、上游错误文本一律**不**登记在这里（A-102）：它们属于 `adapter.json`，
// 处理器里出现站点域名就等于在代码里埋了第二个事实源。
type BuiltinProcessor struct {
	// Name 是 `resolve.builtin` 的取值，也是本包内处理器的唯一标识。
	Name string
	// AdapterID 是声明它的适配器目录名（必须存在且唯一，A-109）。
	AdapterID string
	// Summary 是一句话说明：这个处理器做什么、不做什么。
	Summary string
}

// builtinProcessors 是已注册的处理器表。填充只发生在各处理器文件自己的 `init` 里，
// 因此"代码里有一个处理器"与"注册表里有一项"不会漂移。
var builtinProcessors = map[string]BuiltinProcessor{}

// registerBuiltin 登记一个内置处理器；重复登记、缺字段都在启动期直接 panic——
// 那是程序自己的错误（与 `Load` 的从严口径一致），必须在开发期立刻炸出来，
// 而不是变成运行期"这个站点忽然走错分支"。
func registerBuiltin(processor BuiltinProcessor) {
	if processor.Name == "" {
		panic("adapter: 登记内置处理器时缺少 name（[14 §6.2] 契约 A-109）")
	}
	if processor.AdapterID == "" {
		panic(fmt.Sprintf("adapter: 内置处理器 %q 没有登记所属适配器目录（[14 §6.2] 契约 A-109）", processor.Name))
	}
	if previous, ok := builtinProcessors[processor.Name]; ok {
		panic(fmt.Sprintf("adapter: 内置处理器名 %q 被 %q 与 %q 重复登记（契约 A-109：一个处理器名只对应一个适配器）",
			processor.Name, previous.AdapterID, processor.AdapterID))
	}
	builtinProcessors[processor.Name] = processor
}

// BuiltinProcessorByName 按名字取一个内置处理器。
func BuiltinProcessorByName(name string) (BuiltinProcessor, bool) {
	processor, ok := builtinProcessors[name]
	return processor, ok
}

// BuiltinProcessors 返回全部已注册的内置处理器（按名字排序，顺序稳定）。
func BuiltinProcessors() []BuiltinProcessor {
	out := make([]BuiltinProcessor, 0, len(builtinProcessors))
	for _, processor := range builtinProcessors {
		out = append(out, processor)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// checkBuiltinProcessor 校验 `resolve.builtin` 指向一个**已登记且属于本适配器**的处理器。
//
// 拼错处理器名、把别人的处理器名抄过来，都属于"声明看起来有效、实际跑不起来"的形态；
// 加载期报错比运行期失败的代价小得多（契约 A-116 的口径）。
func checkBuiltinProcessor(adapterID, name string) error {
	processor, ok := builtinProcessors[name]
	if !ok {
		return fmt.Errorf("适配器 %s 的 resolve.builtin 是 %q，但没有登记这个内置处理器（[14 §6.2] 契约 A-109：代码放 internal/adapter/<name>.go 并登记）",
			adapterID, name)
	}
	if processor.AdapterID != adapterID {
		return fmt.Errorf("适配器 %s 的 resolve.builtin 指向 %q，而该处理器登记在适配器 %q 下（契约 A-109：内置处理器必须与它的适配器目录一一对应）",
			adapterID, name, processor.AdapterID)
	}
	return nil
}
