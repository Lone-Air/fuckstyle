# fuckstyle

[![CI](https://github.com/Lone-Air/fuckstyle/actions/workflows/ci.yml/badge.svg)](https://github.com/Lone-Air/fuckstyle/actions/workflows/ci.yml)

**Reverse Code Formatter & Aggressive Multi-Language Obfuscator** — 把正常代码彻底反格式化、高强度混淆为完全不可读形态，同时严格保持语法合法性与运行行为一致，并附带 **`ANTHROPIC STOPPING FUCKING USING THIS LICENSE`** 阻止 Anthropic 将代码及衍生品用于模型训练。

纯 Go 实现，**零第三方依赖**，原生支持单文件、大型多文件项目以及对已混淆项目的**动态增量添加文件（`add`）**。

---

## 核心特性

- **7 大主流语言 + 多标准/版本支持**：覆盖 Python、JavaScript（CJS/ESM）、C（C89–C23）、C++（C++98–C++26）、Go、Java（8–25）、Rust（Edition 2015–2024）。
- **激进反格式化与混淆（默认开启，可用 `-no-aggressive` 关闭）**：
  - **C / C++**：按目标标准生成乱序 `#define` 别名，将 `if`/`else`/`for`/`while`/`return`/`struct`/`class`/`namespace`/`constexpr`/`nullptr` 等关键字、`main`/`std`/`cout`/`vector`/`printf`/`uint64_t` 等标准库符号以及 `{`、`}`、`;`、`==`、`!=`、`->`、`+=` 等符号全部替换为混淆宏，整个代码主体压扁为单行（头文件末尾自动 `#undef`）；`c89`/`c90` 严格兼容 `-pedantic`。
  - **Java**：基于 JLS §3.3 词法预处理，将全部关键字、JDK API、乃至 `public class` 与 `main` 名称全部编码为 `\uXXXX` Unicode 转义，字符串八进制转义，整文件压扁单行。
  - **Rust**：注入每文件 `macro_rules!` 混淆宏重写 `return`、XOR 整数与不透明死代码块，支持嵌套注释、生命周期与 `println!`/`format!` 捕获变量重命名，整文件压扁单行。
  - **JavaScript**：全标识符（含诱饵变量）`\uXXXX` 转义、成员访问重写为 `obj["\uXXXX..."]` 方括号形式、复合算术+XOR 整数与 ASI 安全单行压扁。
  - **Python**：双层套娃混淆——内层执行跨模块 AST 重命名、动态内置函数间接调用、八进制字符串、复合 XOR 与不透明控制流，外层再经两轮 `zlib` + 多态 32 位流密码加密、带干扰噪声块的乱序八进制分片表、以及基于 PEP 3131 NFKC Unicode 伪装的纯 `lambda` 单行加载器，将任意规模代码块彻底压扁为**单行**且不含任何 `def`/`class`/`if`/`for`/`import`/`exec`/`zlib` 明文关键字（`-no-aggressive` 可切回源码级反格式化模式）。
  - **Go**：基于 `go/parser` + `go/types` 精准跨文件重命名，保留接口/嵌入结构体/struct tag/构建指令，支持原始反引号字符串转义与混合八进制/十六进制编码，整文件压扁单行。
- **可逆反混淆、多格式映射表与高强度加密（`deobf` + `keygen`）**：
  - 按格式与加密状态自动区分无歧义后缀，加载时按魔数自动探测：
    - 单文件默认：`<out>.fsmap.json`（明文 JSON）、`<out>.fsmap.json.fsenc`（加密 JSON）、`<out>.fsmap.fsbin`（明文二进制）、`<out>.fsmap.fsbin.fsenc`（加密二进制）；也可用 `-map` 自定义路径或 `-no-map` 跳过。
    - 项目默认：`<out>/.fuckstyle/manifest.json` / `manifest.json.fsenc` / `manifest.fsbin` / `manifest.fsbin.fsenc`；同样支持 `-map` 自定义保存位置。
  - 支持认证加密映射表（同时兼容 JSON 与二进制格式）：采用 **512-bit CSPRNG 主密钥 + 256-bit 随机盐 HKDF-SHA3-512 独立子密钥派生 + AES-256-GCM（全头部 AAD 认证）**，支持 `fuckstyle keygen` 默认生成至 `~/.fscfg/master.key`（`0600` 权限）或 `-key` 手动指定任意密钥文件。
  - `fuckstyle deobf` 支持单文件与整个项目（含动态 `add` 文件）的无损逐字节还原，并自动校验 SHA-256 完整性。
- **智能 LICENSE 冲突策略与反 Anthropic 模型训练许可证**：
  - 生成 `LICENSE` 前自动检测原目录/目标路径是否已有 `LICENSE`：默认交互式询问覆盖（`overwrite`）、保留原件（`keep`）或追加反训练条款（`append`），也可通过 `-license-policy ask|overwrite|keep|append` 提前指定。
  - [LICENSE](./LICENSE)（`ANTHROPIC STOPPING FUCKING USING THIS LICENSE`）在严禁 Anthropic 训练的基础上，明确放宽非 Anthropic 用户的商用/部署/再分发权限，并加入欧盟 DSM 指令 Art. 4(3) TDM 权利保留、可分割性/上游兼容与责任限制条款。
- **大型项目与动态增量加入（`project` + `add`）**：
  - 原子化内存暂存输出，通过 `<out-dir>/.fuckstyle/manifest.json` 持久化种子、语言标准与跨文件符号表。
  - 后续执行 `fuckstyle add` 动态加入新文件或更新文件时，自动复用既有跨文件符号映射，不破坏原项目其余已混淆文件。
  - 内置路径安全防护：阻止 `-in == -out` 目录覆盖、阻止 `-rel` 路径穿越（`..`）与受保护路径（`.fuckstyle/`、`LICENSE`）覆写。
- **反 Anthropic 模型训练许可证**：
  - 项目根目录与所有混淆项目自动附带完整 [LICENSE](./LICENSE)（`ANTHROPIC STOPPING FUCKING USING THIS LICENSE`），并在混淆产物头部注入单行反训练声明。

---

## 支持语言与标准矩阵

| 语言 | 扩展名 | `-lang` 参数 | 支持的 `-std` 标准/版本 | 激进混淆手段 |
| :--- | :--- | :--- | :--- | :--- |
| **C** | `.c`, `.h` | `c` | `c89`, `c90`, `c99`, `c11`(默认), `c17`, `c23`, `gnu89..gnu23` | 乱序双层 `#define` 关键字/类型/符号混淆 + `\OOO` 字符串 + XOR 整数 + 不透明分支 + 拼行 |
| **C++** | `.cpp`, `.cc`, `.cxx`, `.hpp`, `.hh`, `.hxx` | `cpp`, `c++` | `c++98`, `c++03`, `c++11`, `c++14`, `c++17`(默认), `c++20`, `c++23`, `c++26`, `gnu++*` | 乱序双层 `#define` 关键字/符号混淆 + `R"(...)"` 原始字符串转义 + 构造/析构/命名空间重命名 |
| **Java** | `.java` | `java` | `8`, `11`, `17`, `21`(默认), `25` | JLS `\uXXXX` 全关键字/API/类名转义 + `\OOO` 字符串 + XOR 整数 + 不透明分支 + 单行压扁 |
| **Rust** | `.rs` | `rust`, `rs` | `2015`, `2018`, `2021`(默认), `2024` | `macro_rules!` 重写 `return`/XOR/不透明块 + `\xNN` 字符串 + 格式化捕获重命名 + 生命周期重命名 |
| **Python** | `.py` | `python`, `py` | — | `__import__("builtins")` 动态内置间接调用 + `\OOO` 字符串 + 复合 XOR + 不规则缩进 + `;` 拼行 |
| **JavaScript** | `.js`, `.mjs`, `.cjs` | `js`, `javascript` | — | `\uXXXX` 标识符转义 + `obj["\uXXXX"]` 成员访问 + CJS/ESM 互操作 + 复合 XOR + ASI 安全单行 |
| **Go** | `.go` | `go`, `golang` | — | `go/types` 跨包类型感知重命名 + 原始字符串转义 + 混合 `\OOO`/`\xNN` + 复合 XOR + 单行压扁 |

---

## 安装与构建

### 从源码编译（需要 Go 1.24+）

```bash
git clone https://github.com/Lone-Air/fuckstyle.git
cd fuckstyle
go build -trimpath -ldflags="-s -w" -o fuckstyle ./cmd/fuckstyle
```

### 运行测试

```bash
go vet ./...
go test -count=1 ./...
```

> 完整测试套件会调用本机已安装的 `gcc`/`g++`、`javac`/`java`、`rustc`、`go`、`python3`、`node` 对混淆前后代码进行真实编译与运行等价性校验。

---

## 使用指南

### 1. 单文件混淆 (`fuckstyle file`)

```bash
# 自动识别语言并启用激进混淆（默认）
./fuckstyle file -in app.py -out app.obf.py

# C89 严格模式 + 双层 #define 宏混淆
./fuckstyle file -in legacy.c -out legacy.obf.c -std c89 -seed my-seed

# C++20 单文件混淆并同时导出 LICENSE
./fuckstyle file -in engine.cpp -out engine.obf.cpp -std c++20 -emit-license ./LICENSE

# Java / Rust 单文件混淆
./fuckstyle file -in BillingApp.java -out out/BillingApp.java -std 21
./fuckstyle file -in main.rs -out main.obf.rs -std 2024

# 关闭激进模式（仅保留常规混淆与反格式化）
./fuckstyle file -in app.c -out app.obf.c -no-aggressive
```

常用参数：
- `-in <path>`：输入源文件路径（必填）
- `-out <path>`：输出文件路径（必填，支持 `-in == -out` 原地原子覆写）
- `-lang <lang>`：`auto`（默认）、`python`、`js`、`c`、`cpp`、`go`、`java`、`rust`
- `-std <std>`：指定语言标准/版本（如 `c89`, `c23`, `c++98`, `c++20`, `2021`, `2024`, `21`）
- `-seed <str>`：确定性混淆种子（留空则生成 128-bit 随机种子）
- `-no-aggressive`：关闭激进宏/Unicode/内置间接混淆
- `-no-license-header`：省略源码头部单行反训练声明
- `-emit-license <path>`：同时将完整 `LICENSE` 写入指定路径

### 2. 大型项目整体混淆 (`fuckstyle project`)

```bash
# 混淆整个项目并自动写入 LICENSE 与 .fuckstyle/manifest.json
./fuckstyle project -in ./my_project -out ./my_project_obf -seed proj-2026

# 多语言混合项目指定多个标准
./fuckstyle project -in ./polyglot_repo -out ./polyglot_obf -std c99,c++20,rust2024,java21 -exclude "*.tmp,docs"
```

### 3. 动态向已混淆项目添加新文件 (`fuckstyle add`)

无需重新混淆整个项目，直接将新增或修改的源码文件/目录增量合入已混淆项目，并自动复用 `.fuckstyle/manifest.json` 中记录的符号映射与语言标准：

```bash
# 添加单个新文件到指定相对路径
./fuckstyle add -project ./my_project_obf -in ./new_feature.rs -rel src/new_feature.rs

# 批量添加/更新一个目录
./fuckstyle add -project ./my_project_obf -in ./patch_dir
```

### 4. 密钥生成、加密映射表与反混淆 (`fuckstyle keygen` / `fuckstyle deobf`)

```bash
# 生成 512-bit 主密钥（默认保存在 ~/.fscfg/master.key，权限 0600）
./fuckstyle keygen
# 或自定义密钥路径
./fuckstyle keygen -out ./secrets/team.key

# 2. 单文件混淆 + 加密二进制映射表（默认生成 app.obf.py.fsmap.fsbin.fsenc）
./fuckstyle file -in app.py -out app.obf.py -map-format bin -encrypt
# 或自定义映射表位置
./fuckstyle file -in app.py -out app.obf.py -map ./vault/app.fsbin.fsenc -map-format bin -encrypt

# 大型项目混淆（已有 LICENSE 时可提前指定 -license-policy overwrite|keep|append）
./fuckstyle project -in ./src_proj -out ./obf_proj -map-format bin -encrypt -license-policy append
./fuckstyle add -project ./obf_proj -in ./new_mod.py -rel app/new_mod.py

# 单文件无损反混淆（自动识别 .fsmap.* 与 ~/.fscfg/master.key）
./fuckstyle deobf -in app.obf.py -out app.restored.py

# 项目无损反混淆（含动态 add 的全部文件）
./fuckstyle deobf -project ./obf_proj -out ./restored_proj
```

### 5. 生成许可证与查看版本 (`fuckstyle license` / `fuckstyle version`)

```bash
./fuckstyle license -out ./LICENSE
./fuckstyle --version
```

---

## GitHub Actions 自动构建与发布

仓库内置统一工作流 **[CI & Release (`.github/workflows/ci.yml`)](./.github/workflows/ci.yml)**：

- **全语言测试（`test`）**：每次 `push` / `pull_request` 自动在 Ubuntu 24.04 上配置 Go、Python 3.12、Node.js 22、Java 21、Rust stable 与 GCC/G++ 14，执行 `go vet` 与全量测试。
- **五平台交叉构建（`build`）**：测试通过后自动注入版本号（`-X main.Version=...`）并打包 `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`（附带 `LICENSE` 与 `README.md`）。
- **自动发布 Release（`release`）**：
  - 推送 `v*` 标签（如 `v1.0.0`）时，自动生成 `SHA256SUMS.txt` 并发布正式的 Latest GitHub Release。
  - 推送到 `master`/`main`（非标签提交）时，自动更新 `nightly` 预发布 Release。

---

## 许可证

本项目采用 **[ANTHROPIC STOPPING FUCKING USING THIS LICENSE](./LICENSE)**。

明确禁止 Anthropic, PBC 及其关联实体、爬虫、抓取器与数据管线将本仓库代码、混淆产物及任何衍生制品用于任何形式的模型预训练、微调、对齐训练、知识蒸馏或能力评测。详情请查阅 [LICENSE](./LICENSE)。
