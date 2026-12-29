# "新建或打开 PVM 工作区" 对话框原型

资源管理器右键菜单打开的对话框的可交互原型，用来评审界面和流程。纯前端：文件夹的检查结果、虚拟机和已安装的程序都是写死的假数据，不连 daemon，也不运行任何命令。按钮点了以后只显示它会调用的后端方法和参数。

PVM Desktop 现已实现该对话框及 `InspectWorkspaceFolder` 后端接口（`internal/desktop/workspace_folder.go` 与 `cmd/pvm-desktop/frontend/src/workspace_dialog.ts`），包括通用的 `.gitignore / .pvmignore` 提示文案以及 `exists`、`is_dir`、`scan_truncated` 状态处理。`index.html` 仍作为独立的可交互设计原型保留，见 [gui.md](../gui.md) 的 Workspaces 一节。

## 打开

用浏览器直接打开 `index.html`，不需要构建。Newsreader 字体（英文标题）从 Google Fonts 加载，离线时换成系统衬线字体。

顶栏切换六个场景、简体中文或英文、浅色或深色。数字键 1 到 6 也能切场景，地址后面加 `#new`、`#exact`、`#subdir`、`#multi`、`#credentials` 或 `#blocked` 直接打开对应的场景；再点一次当前场景，它回到开始的样子。Esc 或 "取消" 关闭对话框。背景是一个文件管理器，对话框关闭后，它右键菜单里的 "新建或打开 PVM 工作区" 重新打开对话框。

资源管理器里的菜单文本跟随系统语言：简体中文 "新建或打开 PVM 工作区"，繁體中文 "新增或開啟 PVM 工作區"，English "Create or Open PVM Workspace"。

## 六个场景

| 场景 | 文件夹 | 检查结果 | 对话框 |
|---|---|---|---|
| 1 未绑定目录 | `D:\Projects\my-new-app` | 没有匹配 | 新建表单：名称按文件夹名填好，选虚拟机和模式，可以展开等效的 `pvm workspace create` 命令 |
| 2 精确绑定单个 | `D:\Projects\my-project` | `my-project` 就绑在这个文件夹上，虚拟机 dev1 在运行 | 打开终端、打开文件、已安装的程序、命令行或 URL；左下角可以为这个文件夹另建工作区 |
| 3 子目录命中 | `D:\Projects\my-project\packages\web` | 文件夹在 `my-project` 里面 | 同上；路径里的 `packages\web` 标出，写明它在虚拟机里的位置；左下角可以把它单独建为工作区 |
| 4 多台 VM 绑定 | `D:\Projects\my-project` | dev1 上的 `proj-dev1`（挂载）和 dev2 上的 `proj-dev2`（同步，dev2 已停止） | 两张可选的卡片；选 `proj-dev2` 时多出推送和拉取，并说明操作前会先问要不要启动 dev2 |
| 5 凭据安全提示 | `D:\Projects\api-service` | 挂载会带上 `.env` 和 `certs/dev.pem`，上传不会 | 选挂载时警告并禁用创建；一键切到同步后，警告变成一行说明 |
| 6 安全硬拦截 | `C:\Users\me` | pvm 拒绝：它是主目录 | 列出 pvm 不共享的四类位置，标出这一类；"选择其他文件夹…" 在原型里假定选了场景 1 的文件夹 |

## 设计要点

- 对话框正文的第一行总是右键的那个文件夹，带复制按钮。
- 每种情况只有一个主要操作：有工作区时是 "在此处打开终端"，没有时是 "创建工作区"，不能共享时是 "选择其他文件夹…"。
- 工作区的卡片和工作区页的卡片一样：名称、模式、虚拟机及其状态、上次传输。文件夹在工作区下面时，终端和文件管理器直接打开那个子目录。
- 已停止的虚拟机：打开终端、文件、程序，运行命令，推送和拉取，都先确认 "先启动 dev2？"。
- 新建表单里，只读只属于挂载，"上传超过 1 GiB 的内容时不再询问" 只属于同步和复制，不适用的那个禁用。文件夹里有凭据文件时，每种模式的卡片标出它会不会带上它们。
- 挂载共享每一个文件，pvm 会拒绝带凭据的文件夹（`internal/workspace/guard.go`）；同步和复制按忽略规则上传。它们也会带上凭据时，提示在 `.pvmignore` 里排除，同样不能创建。
- 对话框宽 580px，有多个工作区可选时 620px。切换场景、从打开进到新建、换一个工作区时，对话框的大小和内容有 150 到 200 毫秒的过渡；系统要求减少动效时没有。

## 数据约定

对话框只读一个检查结果，字段名就是后端的：

```ts
interface WorkspaceFolderMatch {
  workspace: {
    id: string;
    vm: string;
    mode: "mount" | "sync" | "copy";
    host_path: string;
    guest_path: string;
    read_only: boolean;
    last_transfer: string;
  };
  rel_path: string;           // "" when exact, else e.g. "packages/web"
  guest_target_path: string;  // e.g. "/workspace/my-project/packages/web"
  exact: boolean;
}

interface WorkspaceFolderInspection {
  host_path: string;
  folder_name: string;
  exists: boolean;
  is_dir: boolean;
  suggested_id: string;
  default_vm: string;
  blocked_reason: string;
  mount_credential_hits: string[];
  sync_credential_hits: string[];
  scan_truncated: boolean;
  matches: WorkspaceFolderMatch[];
}
```

按钮对应的调用：

| 操作 | 调用 |
|---|---|
| 在此处打开终端 | `OpenWorkspaceTerminalAt(id, hostDir)` |
| 在终端里运行的程序 | `OpenWorkspaceTerminalApp(id, hostDir, appID)` |
| 打开窗口的程序 | `RunWorkspaceCatalogApp(id, hostDir, appID, start)` |
| 打开文件 | `OpenWorkspaceFilesAt(id, hostDir, start)`，在虚拟机里运行 `thunar <guest_target_path>` |
| 命令行或 URL | `RunWorkspaceAppAt(id, hostDir, target, start)` |
| 推送、拉取 | `SyncWorkspace(id, "push" \| "pull")` |
| 创建工作区 | `CreateWorkspace({ id, vm, mode, host_path, read_only, confirmed, start })` |

虚拟机已停止时，带 `start` 的调用传 `true`。终端和同步没有这个参数，原型按先 `StartVM(vm)`、就绪后再调用来预览。

## 搬进前端

- `index.html` 的样式表分四节：第 1 节是设计变量，第 2 节是 `style.css` 里已有的组件，第 3 节是这个对话框新增的样式，要搬的就是这一节，第 4 节是原型自己的顶栏和背景。
- 脚本的第 1 节是数据约定，第 6 节是对话框的三种画面（新建、打开、不能共享）。第 4 节的帮助函数和 `dom.ts` 里同名的函数形状相同。
- 新图标两个：`arrowRight` 和 `home`。
- 中文标题按应用现有的规则用界面字体，英文标题用 Newsreader。

## 实现备注

- 检查结果不区分凭据是被 `.gitignore` 还是 `.pvmignore` 排除，正式实现采用通用的 `.gitignore / .pvmignore` 文案。
- `exists`、`is_dir` 和 `scan_truncated` 已在 PVM Desktop 的对话框中处理；独立原型 `index.html` 仍仅覆盖上述六个场景。
- 原型只在 Chromium 里运行过。
