# PVM Desktop 改版原型

下一版 PVM Desktop 的可交互原型，用来评审界面和流程。纯前端：数据和任务都是写死的假数据，不连 daemon，也不运行任何命令。

## 打开

用浏览器直接打开 `index.html`，不需要构建。Newsreader 字体（英文标题和 PVM Desktop 字样）从 Google Fonts 加载，离线时换成系统衬线字体。

原型模拟了一个 Windows 桌面：左边是桌面快捷方式，中间是 1100x720 的主窗口，下面是任务栏和托盘。右上角切换中文或英文、浅色或深色。顶部的演示控制切换四个场景：

- 空白（没有虚拟机）：从 "QEMU" 或 "新建" 开始，看第一次使用的样子。
- 正常使用：双击桌面快捷方式，或点标题栏左上角的应用菜单。
- 虚拟机启动失败：双击 "Claude Desktop (dev1)"，看失败的启动卡片。
- 订阅节点消失：打开 "出口"，选 my-sub。

## 文件

| 文件 | 内容 |
|---|---|
| `index.html` | 页面骨架：桌面、主窗口、任务栏、对话框容器 |
| `app.css` | 设计变量（浅色、深色、中文排版）和全部样式 |
| `core.js` | 假数据、状态、任务和启动流程 |
| `views.js` | 主窗口：标题栏、侧栏、各个页面、应用菜单、任务面板 |
| `desk.js` | 桌面图标、开始菜单、任务栏、启动卡片、应用窗口 |
| `dialogs.js` | 对话框和菜单（右键菜单、托盘菜单） |
| `main.js` | 动作表、事件处理、场景、语言、主题和初始化 |

## 原型提出、CLI 还没有的命令

任务面板和对话框里显示的大多是现有的 pvm 命令。下面这些是原型提出的，实现前要先确认：

- `pvm-desktop.exe --launch <vm>/<app>`：桌面快捷方式的目标
- `pvm app uninstall`
- `pvm exit update`：立即更新订阅
- `pvm exit set` 的 `--chain`、`--update-every`、`--transport`
- `pvm exit invite`：现在的邀请由服务器上的 `pvm-exit invite` 生成
- `pvm exit import --subscription - [--list] [--select]`：从标准输入读订阅链接
- 有名字的快照：`pvm snapshot create/restore/rm <name>`，以及 `--disk-only`

## 应用里的实现

PVM Desktop 已按这个原型改版，保留系统窗口边框（没有自绘标题栏），应用菜单和任务按钮放在窗口内的顶栏。说明见 [gui.md](../gui.md) 的 Screens 一节。已实现的部分只用现有的 CLI 命令；上一节列出的命令在 CLI 加上之前，应用里没有对应的功能：桌面快捷方式、卸载应用、订阅更新与链路设置、客户端邀请和多个快照。
