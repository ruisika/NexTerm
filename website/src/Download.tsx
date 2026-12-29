import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { Apple, Check, Copy, Download, ExternalLink, Laptop, Monitor, type LucideIcon } from "lucide-react";

const repo = "ruisika/NexTerm";
export const repository = `https://github.com/${repo}`;
const releasesPage = `${repository}/releases`;
const quarantineCommand = "xattr -dr com.apple.quarantine /Applications/NexTerm.app";

type Language = "zh" | "en";
type Arch = "amd64" | "arm64";
type PlatformId = "windows" | "macos" | "linux";

interface Platform {
  id: PlatformId;
  icon: LucideIcon;
  archs: Arch[];
  asset: (arch: Arch, version: string) => string;
}

const platforms: Platform[] = [
  { id: "windows", icon: Monitor, archs: ["amd64", "arm64"], asset: (arch, version) => `nexterm-desktop_windows_${arch}_${version}.exe` },
  { id: "macos", icon: Apple, archs: ["arm64", "amd64"], asset: (arch, version) => `nexterm-desktop_macos_${arch}_${version}.dmg` },
  { id: "linux", icon: Laptop, archs: ["amd64", "arm64"], asset: (arch, version) => `nexterm-desktop_linux_${arch}_${version}.deb` },
];

const text = {
  zh: {
    names: { windows: "Windows", macos: "macOS", linux: "Linux 桌面" },
    archNames: { amd64: "x64", arm64: "ARM64" }, macArchNames: { amd64: "Intel", arm64: "Apple Silicon" },
    detected: "当前设备", choose: "选择系统",
    download: "下载", version: "最新版本", loading: "正在获取最新版本…",
    releases: "全部版本与更新记录", unavailable: "暂时无法获取安装包，请查看全部版本。",
    copy: "复制", copied: "已复制",
    notes: {
      windows: "运行安装器即可。安装包没有代码签名，提示未知发布者时选择「更多信息 → 仍要运行」。",
      macos: "打开后拖入「应用程序」。浏览器无法识别 Mac 芯片，Intel 机型请选择上方的「Intel」。提示无法验证开发者时，在「系统设置 → 隐私与安全性」选择「仍要打开」；提示已损坏时执行：",
      linux: "需要 GTK 4.14+ 与 WebKitGTK 6.0。下载后执行：",
    },
  },
  en: {
    names: { windows: "Windows", macos: "macOS", linux: "Linux desktop" },
    archNames: { amd64: "x64", arm64: "ARM64" }, macArchNames: { amd64: "Intel", arm64: "Apple Silicon" },
    detected: "This device", choose: "Choose a system",
    download: "Download", version: "Latest version", loading: "Fetching the latest version…",
    releases: "All releases and changelogs", unavailable: "Installer unavailable. Check all releases.",
    copy: "Copy", copied: "Copied",
    notes: {
      windows: "Run the installer. It is not code-signed; if Windows reports an unknown publisher, choose More info → Run anyway.",
      macos: "Open it and drag NexTerm into Applications. Browsers cannot tell Mac chips apart, so on an Intel Mac pick Intel above. If macOS cannot verify the developer, choose Open Anyway in System Settings → Privacy & Security; if it reports the app is damaged, run:",
      linux: "Needs GTK 4.14+ and WebKitGTK 6.0. After downloading, run:",
    },
  },
};

interface Detection { platform: PlatformId; arch: Arch }

// detectDevice reads the platform from the user agent. Macs default to Apple
// Silicon and every other platform to amd64, the most common build; visitors
// on another architecture pick it below.
async function detectDevice(): Promise<Detection | null> {
  const ua = navigator.userAgent;
  if (/Android|iPhone|iPad|iPod/i.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)) return null;
  let platform: PlatformId;
  if (/Windows/i.test(ua)) platform = "windows";
  else if (/Macintosh|Mac OS X/i.test(ua)) platform = "macos";
  else if (/Linux|X11/i.test(ua)) platform = "linux";
  else return null;
  return { platform, arch: platform === "macos" ? "arm64" : "amd64" };
}

interface Release { version: string; assets: Map<string, string> }

interface ReleaseEntry {
  tag_name: string;
  draft?: boolean;
  prerelease?: boolean;
  assets: { name: string; browser_download_url: string }[];
}

function toRelease(entry: ReleaseEntry): Release {
  const prefix = `${releasesPage}/download/${entry.tag_name}/`;
  if (entry.assets.some((asset) => !asset.browser_download_url.startsWith(prefix))) throw new Error("Unexpected release source");
  return { version: entry.tag_name.replace(/^v/, ""), assets: new Map(entry.assets.map((asset) => [asset.name, asset.browser_download_url])) };
}

// fetchLatestRelease reads the release index the Pages workflow publishes next to the site, newest first, and
// falls back to the GitHub API, whose anonymous rate limit visitors share per address.
async function fetchLatestRelease(): Promise<Release> {
  try {
    const response = await fetch("/releases.json", { cache: "no-cache" });
    if (!response.ok) throw new Error(`release index ${response.status}`);
    const entries = await response.json() as unknown;
    if (!Array.isArray(entries)) throw new Error("release index is not a list");
    const stable = (entries as ReleaseEntry[]).find((entry) => !entry.draft && !entry.prerelease && typeof entry.tag_name === "string" && Array.isArray(entry.assets));
    if (!stable) throw new Error("release index has no stable release");
    return toRelease(stable);
  } catch {
    const response = await fetch(`https://api.github.com/repos/${repo}/releases/latest`, { headers: { Accept: "application/vnd.github+json" } });
    if (!response.ok) throw new Error(`GitHub API ${response.status}`);
    return toRelease(await response.json() as ReleaseEntry);
  }
}

export function CopyCommand({ command, language }: { command: string; language: Language }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  };
  return (
    <div className="command">
      <code>{command}</code>
      <button type="button" className="command-copy" onClick={() => void copy()} aria-label={text[language].copy}>
        {copied ? <Check size={15} /> : <Copy size={15} />}
        <span>{copied ? text[language].copied : text[language].copy}</span>
      </button>
    </div>
  );
}

export function DownloadPicker({ language }: { language: Language }) {
  const t = text[language];
  const [detected, setDetected] = useState<Detection | null>(null);
  const [selected, setSelected] = useState<PlatformId>("windows");
  const [arch, setArch] = useState<Arch>("amd64");
  const [release, setRelease] = useState<Release | null>(null);
  const [releaseError, setReleaseError] = useState(false);

  useEffect(() => {
    let active = true;
    void detectDevice().then((device) => {
      if (!active || !device) return;
      setDetected(device);
      setSelected(device.platform);
      setArch(device.arch);
    });
    fetchLatestRelease().then((latest) => active && setRelease(latest)).catch(() => active && setReleaseError(true));
    return () => { active = false; };
  }, []);

  const tabRefs = useRef<Partial<Record<PlatformId, HTMLButtonElement | null>>>({});
  const platform = platforms.find((item) => item.id === selected) ?? platforms[0];
  const effectiveArch = platform.archs.includes(arch) ? arch : platform.archs[0];
  const assetName = release ? platform.asset(effectiveArch, release.version) : null;
  const assetUrl = assetName ? release?.assets.get(assetName) : undefined;
  const PlatformIcon = platform.icon;
  const archNames = platform.id === "macos" ? t.macArchNames : t.archNames;

  // onTabKeyDown moves between platforms with the arrow, Home and End keys, as in the demo tabs.
  const onTabKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    const ids = platforms.map((item) => item.id);
    const index = ids.indexOf(selected);
    const next =
      event.key === "ArrowRight" ? ids[(index + 1) % ids.length]
      : event.key === "ArrowLeft" ? ids[(index - 1 + ids.length) % ids.length]
      : event.key === "Home" ? ids[0]
      : event.key === "End" ? ids[ids.length - 1]
      : null;
    if (!next) return;
    event.preventDefault();
    setSelected(next);
    tabRefs.current[next]?.focus();
  };

  return (
    <div className="download-picker">
      <div className="download-tabs" role="tablist" aria-label={t.choose}>
        {platforms.map((item) => {
          const Icon = item.icon;
          const active = item.id === selected;
          return (
            <button key={item.id} type="button" role="tab" id={`download-tab-${item.id}`} aria-controls="download-panel"
              aria-selected={active} tabIndex={active ? 0 : -1} ref={(element) => { tabRefs.current[item.id] = element; }}
              className={`download-tab ${active ? "is-active" : ""}`} onClick={() => setSelected(item.id)} onKeyDown={onTabKeyDown}>
              <Icon size={16} />
              <span>{t.names[item.id]}</span>
              {detected?.platform === item.id && <span className="download-detected" role="img" aria-label={t.detected} title={t.detected} />}
            </button>
          );
        })}
      </div>

      <div className="download-panel" id="download-panel" role="tabpanel" aria-labelledby={`download-tab-${platform.id}`}>
        <div className="download-head">
          <PlatformIcon size={22} />
          <div>
            <strong>{t.names[platform.id]}</strong>
            <span>
              {assetUrl && release ? `${t.version} v${release.version}` : releaseError || release ? t.unavailable : t.loading}
            </span>
          </div>
        </div>

        {platform.archs.length > 1 && (
          <div className="download-archs" role="group">
            {platform.archs.map((value) => (
              <button key={value} type="button" className={`download-arch ${value === effectiveArch ? "is-active" : ""}`}
                aria-pressed={value === effectiveArch} onClick={() => setArch(value)}>
                {archNames[value]}
              </button>
            ))}
          </div>
        )}

        {assetUrl && <p className="download-note">{t.notes[platform.id]}</p>}
        {platform.id === "macos" && assetUrl && <CopyCommand command={quarantineCommand} language={language} />}
        {platform.id === "linux" && assetUrl && <CopyCommand command={`sudo apt install ./${assetName}`} language={language} />}

        {assetUrl && (
          <div className="download-actions">
            <a className="button button-primary" href={assetUrl} rel="noreferrer">
              <Download size={17} />{t.download} {t.names[platform.id]}{effectiveArch && platform.archs.length > 1 ? ` · ${archNames[effectiveArch]}` : ""}
            </a>
          </div>
        )}
        {assetUrl && <p className="download-file">{assetName}</p>}
      </div>
      <a className="download-releases" href={releasesPage} target="_blank" rel="noreferrer"><ExternalLink size={15} />{t.releases}</a>
    </div>
  );
}
