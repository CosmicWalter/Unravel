import React, { useState, useEffect, useRef, type FormEvent } from "react";
import { createRoot } from "react-dom/client";
import {
  Archive,
  ArrowLeft,
  ArrowUp,
  Check,
  ChevronRight,
  Circle,
  CircleCheck,
  CircleDashed,
  CirclePause,
  Clipboard,
  Database,
  FileText,
  FolderGit2,
  GitMerge,
  Inbox,
  Layers3,
  LoaderCircle,
  LogOut,
  Mail,
  MessageCircle,
  MessagesSquare,
  ImagePlus,
  Paperclip,
  Plus,
  Radio,
  RefreshCw,
  Search,
  Send,
  Settings2,
  Square,
  Terminal,
  Wifi,
  X,
  Zap,
  type LucideIcon,
} from "lucide-react";
import "@fontsource-variable/inter";
import "./style.css";

type Issue = {
  ID: number;
  Title: string;
  Project: string;
  Key: string;
  State: string;
  Session: string;
  Revision: string;
  Error: string;
  Updated: number;
  Sources: string;
};
type Message = {
  ContextStatus?: string;
  ID: number;
  At: number;
  Source: string;
  Sender: string;
  Body: string;
  Link: string;
};
type Run = {
  ID: number;
  Started: number;
  Ended: number;
  State: string;
  Progress: string;
  Revision: string;
  Error: string;
};
type Detail = Issue & { Messages: Message[]; Runs: Run[] };
type RecordFields = Record<string, string>;
type Config = {
  Projects: RecordFields[];
  Devices: RecordFields[];
  [k: string]: string | boolean | RecordFields[];
};
type Snapshot = {
  settings: Config;
  demo: boolean;
  revisions: RecordFields;
  status: Record<string, { State: string; Detail: string; Updated: number }>;
  qr: RecordFields;
};
const sources: Record<string, [string, LucideIcon, string]> = {
  ding: ["钉钉", Send, "#3977ed"],
  "ding-context": ["钉钉上下文", MessagesSquare, "#3977ed"],
  jira: ["Jira", Layers3, "#315dcb"],
  mail: ["邮件", Mail, "#d98535"],
  wechat: ["微信", MessageCircle, "#26976b"],
  note: ["手动录入", FileText, "#757b91"],
  device: ["设备证据", Terminal, "#197e82"],
  agent: ["排查报告", Zap, "#6354d8"],
};
const states: Record<string, [string, LucideIcon]> = {
  queued: ["待排查", CircleDashed],
  running: ["排查中", LoaderCircle],
  waiting: ["待补充", CirclePause],
  done: ["已分析", CircleCheck],
  archived: ["已归档", Archive],
  stopped: ["已停止", Square],
  resuming: ["恢复中", RefreshCw],
};
function Badge({ state }: { state: string }) {
  const [name, Icon] = states[state] || ["未知", Circle];
  return (
    <span className={"badge " + state}>
      <Icon size={13} />
      {name}
    </span>
  );
}
function Source({ name, label = false }: { name: string; label?: boolean }) {
  const [text, Icon, color] = sources[name] || sources.note;
  return (
    <span className="source" title={text}>
      <Icon size={16} color={color} />
      {label && text}
    </span>
  );
}
const date = (t: number) =>
  new Date(t).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
const stamp = (t: number) =>
  new Date(t).toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
  });
async function api<T>(path: string, body?: object): Promise<T> {
  const r = await fetch(
    "/api/" + path,
    body
      ? {
          method: "POST",
          headers: {
            "Content-Type":
              body instanceof Blob
                ? "application/octet-stream"
                : "application/json",
          },
          body: body instanceof Blob ? body : JSON.stringify(body),
        }
      : {},
  );
  if (!r.ok) {
    const text = await r.text();
    if (r.status === 401 && path !== "login")
      window.dispatchEvent(new Event("expired"));
    let reason = text;
    try {
      reason = JSON.parse(text).error;
    } catch {}
    throw Error(reason || "请求失败");
  }
  return r.json();
}
const act = (body: object) => api<{ id: number }>("action", body);
function Brand() {
  return (
    <div className="brand">
      <span className="mark">
        <i />
        <i />
        <i />
      </span>
      Unravel
    </div>
  );
}
function Login({ onDone }: { onDone: () => void }) {
  const [error, setError] = useState(""),
    [value, setValue] = useState("");
  async function login(e: FormEvent) {
    e.preventDefault();
    try {
      await api("login", { Password: value });
      onDone();
    } catch (e) {
      setError(String((e as Error).message));
    }
  }
  return (
    <main className="login">
      <form onSubmit={login}>
        <Brand />
        <h1>登录工作台</h1>
        <label>
          访问密码
          <input
            type="password"
            autoComplete="current-password"
            required
            placeholder="输入访问密码"
            value={value}
            onChange={(e) => setValue(e.target.value)}
          />
        </label>
        {error && <p className="error">{error}</p>}
        <button className="primary">
          登录 <ChevronRight size={16} />
        </button>
      </form>
    </main>
  );
}
function Copy({ text }: { text: string }) {
  const [copied, set] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      const t = document.createElement("textarea");
      t.value = text;
      document.body.appendChild(t);
      t.select();
      document.execCommand("copy");
      t.remove();
    }
    set(true);
    setTimeout(() => set(false), 1500);
  }
  return (
    <button className="soft" onClick={copy}>
      {copied ? <Check /> : <Clipboard />}
      {copied ? "已复制" : "复制回复"}
    </button>
  );
}
function Entry({
  item,
  onRefresh,
}: {
  item: Message;
  onRefresh?: () => Promise<void>;
}) {
  const agent = item.Source === "agent";
  const [checking, setChecking] = useState(false);
  const [main, reply] = agent
    ? item.Body.split(/\n[#* ]*回复草稿[*：: ]*\n?/)
    : [item.Body];
  return (
    <article className={agent ? "report" : "entry"}>
      <div className="meta">
        <Source name={item.Source} />
        <strong>
          {agent ? "排查报告" : item.Sender || sources[item.Source]?.[0]}
        </strong>
        <span>#{item.ID}</span>
        <time>{date(item.At)}</time>
        {item.Link?.match(/^https?:\/\//) && (
          <a href={item.Link} target="_blank" rel="noreferrer">
            查看原文 ↗
          </a>
        )}
      </div>
      <div className="prose">
        {main.split("\n").map((v, i) =>
          /^(问题摘要|可能根因|代码位置|证据|待补充)$/.test(v.trim()) ? (
            <h4 key={i}>{v}</h4>
          ) : (
            <React.Fragment key={i}>
              {v}
              {"\n"}
            </React.Fragment>
          ),
        )}
      </div>
      {item.Source === "ding" && (item.ContextStatus || onRefresh) && (
        <div className="ding-context">
          <small>{item.ContextStatus || "旧消息尚未检查引用和话题"}</small>
          {onRefresh && (
            <button
              type="button"
              className="soft"
              disabled={checking}
              onClick={async () => {
                setChecking(true);
                try {
                  await onRefresh();
                } finally {
                  setChecking(false);
                }
              }}
            >
              <RefreshCw className={checking ? "spin" : ""} />
              {checking ? "正在补查" : "补查上下文"}
            </button>
          )}
        </div>
      )}
      {reply && (
        <div className="draft">
          <div className="row">
            <strong>回复草稿</strong>
            <Copy text={reply.trim()} />
          </div>
          <div className="prose">{reply.trim()}</div>
        </div>
      )}
    </article>
  );
}
const sections = ["消息渠道", "代码项目", "模型服务", "诊断设备", "运行状态"];
type Action = (a: object) => Promise<void>;
function Preferences({
  state,
  refresh,
  notify,
}: {
  state: Snapshot;
  refresh: () => Promise<void>;
  notify: (t: string) => void;
}) {
  const [config, set] = useState<Config>(() => structuredClone(state.settings)),
    [tab, choose] = useState(0);
  function update(key: string, value: string | boolean) {
    set({ ...config, [key]: value });
  }
  function field(
    key: string,
    label: string,
    placeholder = "",
    password = false,
  ) {
    return (
      <label>
        {label}
        <input
          autoComplete="off"
          type={password ? "password" : "text"}
          value={String(config[key] || "")}
          placeholder={placeholder}
          onChange={(e) => update(key, e.target.value)}
        />
      </label>
    );
  }
  function checkbox(key: string, label: string) {
    return (
      <label className="toggle">
        <input
          type="checkbox"
          checked={!!config[key]}
          onChange={(e) => update(key, e.target.checked)}
        />
        {label}
      </label>
    );
  }
  function health(key: string) {
    const h = state.status[key];
    return h ? (
      <div className={"hint " + h.State}>
        {h.Detail} · {stamp(h.Updated)}
      </div>
    ) : null;
  }
  async function save() {
    if (state.demo) throw Error("演示模式仅使用模拟数据");
    const next = await api<Config>("settings", config);
    set(next);
    await refresh();
    notify("已保存");
  }
  const run: Action = async (a) => {
    try {
      await act(a);
      await refresh();
      notify("操作已提交");
    } catch (e) {
      notify((e as Error).message);
    }
  };
  function connect(key: string) {
    return (
      <>
        <button
          className="soft"
          onClick={() => run({ Action: "login", Channel: key })}
        >
          <Radio />
          扫码登录
        </button>
        {health(key)}
        {state.qr[key] && (
          <img
            className="qr"
            src={"/api/qr/" + key + "?v=" + state.qr[key]}
            alt="授权二维码"
          />
        )}
      </>
    );
  }
  function history(key: string) {
    return (
      <button onClick={() => run({ Action: "import", Channel: key, Days: 7 })}>
        导入近 7 天
      </button>
    );
  }
  function editors(group: "Projects" | "Devices") {
    const projects = group === "Projects";
    const records = config[group] || [];
    function change(rows: RecordFields[]) {
      set({ ...config, [group]: rows });
    }
    return (
      <>
        {records.map((row, index) => {
          const patch = (key: string, value: string) =>
            change(
              records.map((r, i) => (i === index ? { ...r, [key]: value } : r)),
            );
          function input(key: string, title: string, hint = "", kind = "text") {
            return (
              <label>
                {title}
                {kind === "area" ? (
                  <textarea
                    value={row[key] || ""}
                    placeholder={hint}
                    onChange={(e) => patch(key, e.target.value)}
                  />
                ) : (
                  <input
                    autoComplete="off"
                    type={kind}
                    value={row[key] || ""}
                    onChange={(e) => patch(key, e.target.value)}
                    placeholder={hint}
                  />
                )}
              </label>
            );
          }
          return (
            <section className="setting" key={index}>
              <div className="row">
                <h3>
                  {row.Name || (projects ? "新项目" : "新设备")}{" "}
                  {projects && index === 0 && <small>默认</small>}
                </h3>
                {(!projects || index > 0) && (
                  <button
                    onClick={() =>
                      change(records.filter((_, i) => i !== index))
                    }
                  >
                    移除
                  </button>
                )}
              </div>
              {input("Name", "名称")}
              {projects ? (
                <>
                  {input("Match", "匹配项", "项目代号、主题或发件人，逗号分隔")}
                  <label>
                    源码
                    <select
                      value={row.Kind}
                      onChange={(e) => patch("Kind", e.target.value)}
                    >
                      <option value="none">仅分析消息</option>
                      <option value="git">Git</option>
                      <option value="svn">SVN</option>
                    </select>
                  </label>
                  {row.Kind !== "none" && (
                    <>
                      {input("Repository", "仓库 URL", "https://…")}
                      {input("Ref", "分支或版本", "留空使用默认版本")}
                      <div className="pair">
                        {input("User", "只读用户")}
                        {input("Password", "密码或令牌", "", "password")}
                      </div>
                      <button
                        className="soft"
                        onClick={() =>
                          save()
                            .then(() =>
                              run({ Action: "sync", Project: row.Name }),
                            )
                            .catch((e) => notify(e.message))
                        }
                      >
                        <RefreshCw />
                        保存并同步
                      </button>{" "}
                      <small>{state.revisions[row.Name]?.slice(0, 14)}</small>
                      {health("source:" + row.Name)}
                    </>
                  )}
                  {input("Rules", "排查规则", "", "area")}
                  {input(
                    "Knowledge",
                    "知识文档",
                    "粘贴项目说明、已知问题和诊断方法",
                    "area",
                  )}
                </>
              ) : (
                <>
                  {input(
                    "URL",
                    "只读 HTTP GET",
                    "固定 URL，可用 {target} 作为查询参数值",
                  )}
                  <div className="pair">
                    {input(
                      "Header",
                      "认证字段",
                      "Authorization 或 query:token",
                    )}
                    {input("Token", "字段值", "", "password")}
                  </div>
                  {input("Host", "SSH 主机", "host:port")}
                  {input("HostKey", "主机指纹", "SHA256:…")}
                  <div className="pair">
                    {input("User", "只读账号")}
                    {input("Password", "密码", "", "password")}
                  </div>
                  {input("LogPath", "SFTP 日志文件", "绝对路径")}
                </>
              )}
            </section>
          );
        })}
        <button
          className="soft"
          onClick={() =>
            change([
              ...records,
              projects ? { Name: "", Kind: "none" } : { Name: "" },
            ])
          }
        >
          <Plus />
          添加{projects ? "项目" : "设备"}
        </button>
      </>
    );
  }
  return (
    <div className="settings">
      <div className="tabs">
        {sections.map((v, i) => (
          <button
            key={i}
            className={tab === i ? "active" : ""}
            onClick={() => choose(i)}
          >
            {v}
          </button>
        ))}
      </div>
      <div className="formbody">
        {tab === 0 && (
          <>
            <section className="setting">
              <div className="row">
                {checkbox("Ding", "钉钉 · @我")}
                {history("ding")}
              </div>
              {connect("ding")}
              {health("ding-history")}
              <p className="hint">
                仅补读点名明确引用的消息和同话题回复。不会读取相邻的普通群聊。新增证据将继续原会话。
              </p>
            </section>
            <section className="setting">
              <div className="row">
                {checkbox("Mail", "邮件")}
                {history("mail")}
              </div>
              {field("Mailbox", "邮箱地址")}
              {field(
                "IMAPHost",
                "IMAP 服务器（钉钉托管邮箱留空）",
                "imap.example.org",
              )}
              {!!config.IMAPHost && (
                <>
                  {field(
                    "IMAPPassword",
                    "邮箱客户端授权码",
                    "仅在此处填写",
                    true,
                  )}
                  <p className="hint">
                    使用 TLS 端口 993 只读收件箱，保留邮件未读状态。
                  </p>
                </>
              )}
              {!config.IMAPHost && (
                <p className="hint">
                  默认使用钉钉授权。第三方邮箱需填写原服务商的 IMAP
                  服务器和授权码。
                </p>
              )}
              {field("MailRules", "主题或发件人匹配", "多个关键词用逗号分隔")}
              <button
                className="soft"
                onClick={() => save().catch((e) => notify(e.message))}
              >
                <RefreshCw />
                保存并同步
              </button>
              {health("mail")}
            </section>
            <section className="setting">
              {checkbox("WeChat", "微信 · ClawBot")}
              {connect("wechat")}
              <p className="hint">
                微信合并记录卡片无法直接读取。可复制整段文字发给机器人，或在收件箱点“导入群聊”校对多张截图。
              </p>
              {checkbox("WeChatOCR", "自动识别本人私聊发送的截图")}
              <p className="hint">
                需在服务器安装中英文
                Tesseract。启用后，图片在本机识别，识别结果会自动提交给模型。分开发送的截图可能分别建单。
              </p>
              {field(
                "WeChatUser",
                "我的微信机器人会话 ID",
                "启用后发一条私聊，根据上方提示绑定",
              )}
            </section>
            <section className="setting">
              <div className="row">
                {checkbox("Jira", "Jira")}
                {history("jira")}
              </div>
              {field("JiraURL", "Jira 站点根地址", "https://jira.example.org")}
              <p className="hint">
                使用服务端可访问的站点地址。粘贴仪表盘或工单地址时会自动提取根路径。Chrome
                登录状态不会同步到服务端。
              </p>
              {field("JiraProjects", "项目代号", "APP, WEB")}
              <div className="pair">
                {field("JiraUser", "用户名")}
                {field("JiraPassword", "密码或令牌", "", true)}
              </div>
              {health("jira")}
            </section>
          </>
        )}
        {tab === 1 && editors("Projects")}
        {tab === 3 && editors("Devices")}
        {tab === 2 && (
          <section className="setting">
            <h3>OpenCode · CLIProxyAPI</h3>
            {field("Endpoint", "兼容接口地址", "https://…/v1")}
            {field("Model", "模型 ID")}
            {field("APIKey", "专用密钥", "", true)}
            <button
              className="soft"
              onClick={() =>
                save()
                  .then(() => run({ Action: "test" }))
                  .catch((e) => notify(e.message))
              }
            >
              <Wifi />
              保存并检测
            </button>
            {health("model")}
            <p className="hint">
              排查时会将问题正文、相关源码片段和选中的证据发送至此模型服务。
            </p>
          </section>
        )}
        {tab === 4 && (
          <>
            <div className="setting">
              <h3>单任务队列</h3>
              <p>并发 1 · 单次排查最长 12 分钟</p>
              {Object.keys(state.status).map((k) => (
                <div key={k}>
                  <b>{sources[k]?.[0] || k}</b>
                  {health(k)}
                </div>
              ))}
            </div>
          </>
        )}
      </div>
      <footer>
        <small>{state.demo ? "示例模式" : "首次启用从当前时间接收"}</small>
        <button
          className="primary"
          disabled={state.demo}
          onClick={() => save().catch((e) => notify(e.message))}
        >
          保存设置
        </button>
      </footer>
    </div>
  );
}
function ChatImport({
  config,
  project,
  list,
  busy,
  onImport,
  close,
}: {
  config: Config;
  project: string;
  list: Issue[];
  busy: boolean;
  onImport: Action;
  close: () => void;
}) {
  const [body, setBody] = useState(""),
    [progress, setProgress] = useState(""),
    [error, setError] = useState(""),
    [target, setTarget] = useState("");
  const picker = useRef<HTMLInputElement>(null);
  const size = new TextEncoder().encode(body.trim()).length;
  async function append(files: File[]) {
    if (busy || progress || !files.length) return;
    if (files.length > 6) {
      setError("一次最多选择 6 张截图");
      return;
    }
    setError("");
    try {
      for (const [i, f] of files.entries()) {
        if (f.size > 8 * 1024 * 1024) throw Error("每张截图上限 8 MiB");
        setProgress(`正在识别 ${i + 1} / ${files.length}`);
        const { text } = await api<{ text: string }>("chat/ocr", f);
        setBody((v) => (v ? v.trimEnd() + "\n\n" + text : text));
      }
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setProgress("");
    }
  }
  const disabled = busy || !!progress || !body.trim() || size > 18000;
  return (
    <form
      className="chat-import"
      onSubmit={(e) => {
        e.preventDefault();
        if (disabled) return;
        const f = Object.fromEntries(new FormData(e.currentTarget));
        void onImport({ ...f, Action: "chat", ID: Number(target), Body: body });
      }}
    >
      <p className="hint">
        复制群聊文字或粘贴截图。多张图按添加顺序合并，提交前请核对人物、时间和敏感信息。
      </p>
      <button
        className="image-picker"
        disabled={!!progress || busy}
        type="button"
        onClick={() => picker.current?.click()}
      >
        {progress ? <LoaderCircle className="spin" /> : <ImagePlus />}
        {progress || "选择截图 · PNG / JPEG"}
      </button>
      <input
        ref={picker}
        type="file"
        accept="image/png,image/jpeg"
        multiple
        hidden
        onChange={(e) => {
          void append(Array.from(e.target.files || []));
          e.target.value = "";
        }}
      />
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      <label>
        聊天记录
        <textarea
          rows={8}
          value={body}
          autoFocus
          placeholder="在这里粘贴文字或截图…"
          onChange={(e) => setBody(e.target.value)}
          onPaste={(e) => {
            const files = Array.from(e.clipboardData.files);
            if (files.length) {
              e.preventDefault();
              void append(files);
            }
          }}
        />
      </label>
      {size > 18000 && (
        <p className="error">超过 18 KB，请分段追加到同一问题。</p>
      )}
      <div className="pair">
        <label>
          导入到
          <select value={target} onChange={(e) => setTarget(e.target.value)}>
            <option value="">按工单号关联或新建</option>
            {list
              .filter((i) => i.State !== "archived")
              .map((i) => (
                <option value={i.ID} key={i.ID}>
                  #{i.ID} · {i.Title}
                </option>
              ))}
          </select>
        </label>
        {!target && (
          <label>
            所属项目
            <select name="Project" defaultValue={project}>
              <option value="">自动匹配</option>
              {config.Projects.map((p) => (
                <option key={p.Name}>{p.Name}</option>
              ))}
            </select>
          </label>
        )}
      </div>
      {!target && (
        <label>
          标题（可选）
          <input
            name="Title"
            maxLength={100}
            placeholder="留空取聊天内容开头"
          />
        </label>
      )}
      <small>只保存识别文字。提交后将文字交给已配置的模型排查。</small>
      <footer>
        <button type="button" onClick={close}>
          取消
        </button>
        <button className="primary" disabled={disabled}>
          {target ? "追加并继续排查" : "导入并排查"}
        </button>
      </footer>
    </form>
  );
}

function Workspace() {
  const [snap, setSnap] = useState<Snapshot>(),
    [list, setList] = useState<Issue[]>([]),
    [id, pick] = useState(0),
    [detail, show] = useState<Detail>();
  const [auth, allow] = useState(true),
    [source, filter] = useState(""),
    [state, select] = useState(""),
    [project, setProject] = useState(""),
    [query, search] = useState("");
  const [modal, open] = useState(
      window.location.hash === "#chat" ? "导入群聊" : "",
    ),
    [tab, view] = useState(0),
    [input, write] = useState(""),
    [toast, notice] = useState(""),
    [mobile, focus] = useState(false);
  const [busy, working] = useState(false),
    [menu, toggle] = useState(false);
  const sequence = useRef(0),
    file = useRef<HTMLInputElement>(null),
    panel = useRef<HTMLDivElement>(null);
  function notify(t: string) {
    notice(t);
    setTimeout(() => notice((v) => (v === t ? "" : v)), 4500);
  }
  const visible = list.filter(
    (i) =>
      (!project || i.Project === project) &&
      (!source || i.Sources.split(",").includes(source)) &&
      (state ? i.State === state : i.State !== "archived") &&
      (i.Title + i.Key + " " + i.ID)
        .toLowerCase()
        .includes(query.toLowerCase()),
  );
  const selected = visible.some((i) => i.ID === id) ? id : visible[0]?.ID || 0;
  const d = detail?.ID === selected ? detail : undefined;
  async function refresh() {
    const n = ++sequence.current;
    try {
      const [a, b] = await Promise.all([
        api<Snapshot>("state"),
        api<Issue[]>("issues"),
      ]);
      if (n !== sequence.current) return;
      setSnap(a);
      setList(b);
      if (selected) {
        const item = await api<Detail>("issues/" + selected);
        if (n === sequence.current) show(item);
      }
    } catch (e) {
      if ((e as Error).message.includes("登录")) allow(false);
      else notify("连接中断，正在重试");
    }
  }
  useEffect(() => {
    const expire = () => {
      allow(false);
      setSnap(undefined);
      setList([]);
      show(undefined);
      write("");
      open("");
    };
    window.addEventListener("expired", expire);
    return () => window.removeEventListener("expired", expire);
  }, []);
  useEffect(() => {
    if (!auth) return;
    let stop = false,
      timer = 0;
    async function loop() {
      await refresh();
      if (!stop) timer = window.setTimeout(loop, 1800);
    }
    loop();
    return () => {
      stop = true;
      clearTimeout(timer);
    };
  }, [selected, auth]);
  useEffect(() => {
    write("");
    view(0);
    if (selected) pick(selected);
    else focus(false);
    if (panel.current) panel.current.scrollTop = 0;
  }, [selected]);
  useEffect(() => {
    if (tab === 0 && d && d.Messages.length > 1 && panel.current) {
      panel.current.lastElementChild?.scrollIntoView({ block: "start" });
    }
  }, [d?.Messages.length, tab]);
  if (!auth)
    return (
      <Login
        onDone={() => {
          if (window.location.hash === "#chat") open("导入群聊");
          allow(true);
        }}
      />
    );
  if (!snap)
    return (
      <main className="loading">
        <Brand />
        <LoaderCircle />
      </main>
    );
  const config = snap.settings;
  async function action(a: object) {
    if (busy) return;
    working(true);
    try {
      const r = await act({ ID: selected, ...a });
      open("");
      write("");
      if ("Action" in a && a.Action === "archive") {
        pick(0);
        focus(false);
      } else if (r.id) {
        pick(r.id);
        select("");
        filter("");
        search("");
        setProject("");
        focus(true);
      }
      await refresh();
    } catch (e) {
      notify((e as Error).message);
    } finally {
      working(false);
    }
  }
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = Object.fromEntries(new FormData(e.currentTarget));
    if (modal === "新建问题") action({ ...f, ID: 0, Action: "message" });
    else if (modal === "合并问题")
      action({ Action: "merge", Target: Number(f.Target) });
    else action({ ...f, Action: "collect" });
  }
  const total = list.filter((i) => i.State !== "archived");
  const nav = (key: string, text: string, Icon: LucideIcon, count: number) => (
    <button
      key={key}
      className={"nav " + (!source && state === key ? "active" : "")}
      onClick={() => {
        select(key);
        filter("");
        toggle(false);
      }}
    >
      <Icon />
      {text}
      <span>{count || ""}</span>
    </button>
  );
  return (
    <main
      className={"app " + (mobile ? "reading " : "") + (menu ? "showmenu" : "")}
    >
      <aside>
        <Brand />
        <button className="primary add" onClick={() => open("新建问题")}>
          <Plus />
          新建问题
        </button>
        <button className="soft import-chat" onClick={() => open("导入群聊")}>
          <MessagesSquare />
          导入群聊
        </button>
        <select
          className="project"
          value={project}
          onChange={(e) => setProject(e.target.value)}
        >
          <option value="">全部项目</option>
          {config.Projects.map((p) => (
            <option key={p.Name}>{p.Name}</option>
          ))}
        </select>
        {nav("", "收件箱", Inbox, total.length)}
        {["queued", "running", "waiting", "done", "archived"].map((k) =>
          nav(
            k,
            states[k][0],
            states[k][1],
            list.filter((i) => i.State === k).length,
          ),
        )}
        <h5>消息来源</h5>
        {["ding", "jira", "mail", "wechat"].map((k) => (
          <button
            key={k}
            className={"nav " + (source === k ? "active" : "")}
            onClick={() => {
              filter(k);
              select("");
              toggle(false);
            }}
          >
            <Source name={k} label />
            <span>
              {total.filter((i) => i.Sources.includes(k)).length || ""}
            </span>
          </button>
        ))}
        <div className="bottom">
          <button className="nav" onClick={() => open("系统设置")}>
            <Settings2 />
            系统设置
          </button>
          <div className="account">
            <span className="avatar">U</span>
            <div>
              <b>{snap.demo ? "演示工作台" : "个人工作台"}</b>
              <small>
                <i />
                {snap.demo
                  ? "模拟运行"
                  : config.APIKey
                    ? "队列已启用"
                    : "待配置模型"}
              </small>
            </div>
            <button
              aria-label="退出登录"
              onClick={() =>
                api("logout", {}).then(() =>
                  window.dispatchEvent(new Event("expired")),
                )
              }
            >
              <LogOut />
            </button>
          </div>
        </div>
      </aside>
      <section className="inbox">
        <header>
          <button className="mobile" onClick={() => toggle(!menu)}>
            <Layers3 />
          </button>
          <h2>
            {source ? sources[source][0] : state ? states[state][0] : "收件箱"}{" "}
            <span>{visible.length}</span>
          </h2>
          <button title="刷新" onClick={refresh}>
            <RefreshCw />
          </button>
          <button
            className="mobile"
            aria-label="导入群聊"
            onClick={() => open("导入群聊")}
          >
            <MessagesSquare />
          </button>
          <button className="mobile" onClick={() => open("新建问题")}>
            <Plus />
          </button>
        </header>
        <div className="search">
          <Search size={16} />
          <input
            placeholder="搜索问题或工单号"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </div>
        <div className="cards">
          {visible.map((i) => (
            <button
              key={i.ID}
              className={"item " + (i.ID === selected ? "selected" : "")}
              onClick={() => {
                pick(i.ID);
                focus(true);
              }}
            >
              <div className="row">
                <span className="tags">
                  {i.Sources.split(",").map((k) => (
                    <Source key={k} name={k} />
                  ))}
                  {i.Key || "#" + i.ID}
                </span>
                <time>{date(i.Updated)}</time>
              </div>
              <strong>{i.Title}</strong>
              <div className="row">
                <Badge state={i.State} />
                <small>{i.Project}</small>
              </div>
            </button>
          ))}
          {!visible.length && (
            <div className="empty">
              <Inbox />
              <b>暂无问题</b>
              <button onClick={() => open("新建问题")}>手动录入</button>
            </div>
          )}
        </div>
      </section>
      <section className="detail">
        {!d ? (
          <div className="empty welcome">
            <div className="glyph">
              <Inbox />
            </div>
            <h2>{selected ? "正在加载" : "等待新的问题"}</h2>
            {!selected && (
              <>
                <p>接入消息渠道，或手动录入第一条问题。</p>
                <div className="tags">
                  <button className="soft" onClick={() => open("系统设置")}>
                    <Settings2 />
                    配置渠道
                  </button>
                  <button className="primary" onClick={() => open("新建问题")}>
                    <Plus />
                    新建问题
                  </button>
                </div>
              </>
            )}
          </div>
        ) : (
          <>
            <header>
              <button className="mobile" onClick={() => focus(false)}>
                <ArrowLeft />
              </button>
              <span className="tags">
                <FolderGit2 />
                {d.Project}
                <ChevronRight />
                {d.Key || "#" + d.ID}
              </span>
              <span className="actions">
                {d.State === "running" || d.State === "queued" ? (
                  <button onClick={() => action({ Action: "stop" })}>
                    <Square />
                    停止
                  </button>
                ) : (
                  <button onClick={() => action({ Action: "retry" })}>
                    <RefreshCw />
                    重试
                  </button>
                )}
                <button title="合并问题" onClick={() => open("合并问题")}>
                  <GitMerge />
                </button>
                <button
                  title="归档"
                  onClick={() => action({ Action: "archive" })}
                >
                  <Archive />
                </button>
              </span>
            </header>
            <div className="heading">
              <Badge state={d.State} />
              <h1>{d.Title}</h1>
              <div className="tabs">
                {["排查会话", "证据", "执行记录"].map((t, i) => (
                  <button
                    key={t}
                    className={tab === i ? "active" : ""}
                    onClick={() => view(i)}
                  >
                    {t}
                  </button>
                ))}
              </div>
            </div>
            <div ref={panel} className="scroll">
              {tab !== 2 ? (
                d.Messages.filter((m) => tab === 0 || m.Source !== "agent").map(
                  (m) => (
                    <Entry
                      key={m.ID}
                      item={m}
                      onRefresh={
                        m.Source === "ding" &&
                        config.Ding &&
                        !snap.demo &&
                        d.State !== "archived"
                          ? async () => {
                              try {
                                await act({
                                  Action: "ding-context",
                                  ID: d.ID,
                                  Target: m.ID,
                                });
                                await refresh();
                                notify("上下文检查完成，有新证据时自动续查");
                              } catch (e) {
                                notify((e as Error).message);
                              }
                            }
                          : undefined
                      }
                    />
                  ),
                )
              ) : (
                <>
                  <div className="hint">
                    会话 ID · {d.Session || "尚未创建"}
                  </div>
                  {d.Runs?.map((r) => (
                    <div className="setting" key={r.ID}>
                      <div className="row">
                        <b>运行 #{r.ID}</b>
                        <Badge state={r.State} />
                      </div>
                      <p>{r.Error || r.Progress || "等待执行"}</p>
                      <small>
                        {r.Started ? date(r.Started) : "—"} ·{" "}
                        {r.Revision || "无版本"}
                      </small>
                    </div>
                  ))}
                </>
              )}
              {d.Error && <p className="error">{d.Error}</p>}
              {d.State === "running" && (
                <p className="tags">
                  <LoaderCircle className="spin" />
                  {d.Runs?.find((r) => r.State === "running")?.Progress}
                </p>
              )}
            </div>
            <div className="composer">
              <textarea
                placeholder="补充线索，继续排查…"
                value={input}
                onChange={(e) => write(e.target.value)}
                onKeyDown={(e) => {
                  if (
                    e.key === "Enter" &&
                    (e.ctrlKey || e.metaKey) &&
                    input.trim()
                  )
                    action({ Action: "message", Body: input });
                }}
              />
              <div className="row">
                <div className="tags">
                  <button
                    title="添加文本文件"
                    onClick={() => file.current?.click()}
                  >
                    <Paperclip />
                  </button>
                  <input
                    type="file"
                    ref={file}
                    hidden
                    accept=".log,.txt,.json,.csv,.md"
                    onChange={async (e) => {
                      const f = e.target.files?.[0];
                      if (!f) return;
                      if (f.size > 100000) {
                        notify("请选取小于 100 KB 的文本片段");
                        return;
                      }
                      const text = await f.text();
                      write((v) => v + "\n" + f.name + "\n" + text);
                      e.target.value = "";
                    }}
                  />
                  <button onClick={() => open("设备诊断")}>
                    <Database />
                    设备诊断
                  </button>
                </div>
                <button
                  className="primary"
                  disabled={busy || !input.trim()}
                  onClick={() => action({ Action: "message", Body: input })}
                >
                  继续排查 <ArrowUp />
                </button>
              </div>
            </div>
          </>
        )}
      </section>
      {modal && (
        <div
          className="overlay"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) open("");
          }}
        >
          <div
            role="dialog"
            aria-label={modal}
            className={"modal " + (modal === "系统设置" ? "wide" : "")}
          >
            <header>
              <h2>{modal}</h2>
              <button onClick={() => open("")}>
                <X />
              </button>
            </header>
            {modal === "系统设置" ? (
              <Preferences state={snap} refresh={refresh} notify={notify} />
            ) : modal === "导入群聊" ? (
              <ChatImport
                config={config}
                project={project}
                list={list}
                busy={busy}
                onImport={action}
                close={() => open("")}
              />
            ) : (
              <form onSubmit={submit}>
                {modal === "新建问题" ? (
                  <>
                    <label>
                      所属项目
                      <select name="Project" defaultValue={project}>
                        {config.Projects.map((p) => (
                          <option key={p.Name}>{p.Name}</option>
                        ))}
                      </select>
                    </label>
                    <label>
                      标题
                      <input name="Title" required autoFocus maxLength={100} />
                    </label>
                    <label>
                      问题描述
                      <textarea
                        name="Body"
                        rows={6}
                        required
                        maxLength={60000}
                      />
                    </label>
                  </>
                ) : modal === "合并问题" ? (
                  <label>
                    合并到目标问题并继续排查
                    <select name="Target" required defaultValue="">
                      <option value="">选择同项目的问题</option>
                      {list
                        .filter(
                          (i) =>
                            i.Project === d?.Project &&
                            i.ID !== selected &&
                            i.State !== "running",
                        )
                        .map((i) => (
                          <option value={i.ID} key={i.ID}>
                            {i.Title}
                          </option>
                        ))}
                    </select>
                  </label>
                ) : (
                  <>
                    {config.Devices.length ? (
                      <>
                        <label>
                          采集目标
                          <select name="Device" required defaultValue="">
                            <option value="">请选择设备</option>
                            {config.Devices.map((v) => (
                              <option key={v.Name}>{v.Name}</option>
                            ))}
                          </select>
                        </label>
                        <label>
                          查询值 / 日志过滤
                          <input name="Filter" />
                        </label>
                      </>
                    ) : (
                      <button type="button" onClick={() => open("系统设置")}>
                        请先在设置里登记设备 →
                      </button>
                    )}
                  </>
                )}
                <footer>
                  <button type="button" onClick={() => open("")}>
                    取消
                  </button>
                  <button
                    className="primary"
                    disabled={
                      busy || (modal === "设备诊断" && !config.Devices.length)
                    }
                  >
                    {modal === "设备诊断"
                      ? "采集并排查"
                      : modal === "合并问题"
                        ? "确认合并"
                        : "开始排查"}
                  </button>
                </footer>
              </form>
            )}
          </div>
        </div>
      )}
      {toast && (
        <div className="toast" role="status">
          {toast}
        </div>
      )}
    </main>
  );
}
createRoot(document.getElementById("root")!).render(<Workspace />);
