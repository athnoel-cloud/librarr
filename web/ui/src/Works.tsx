// The redesign's visual screens (audits/refonte-ui-2026-12.md): Home, the
// library as works (one cover per series or book) and the work page with its
// volumes. Data comes from /api/works (grouped server-side, volumes read in
// Kavita) plus /api/downloads and /api/wishlist.
import { useEffect, useState, type ReactNode } from "react";
import { api, type DownloadJob, type MediaType, type WishlistItem } from "./api";
import { activeStatuses } from "./Downloads";
import { useTranslation } from "./i18n";
import { translateReason } from "./reasons";

export interface Work {
  key: string;
  title: string;
  author?: string;
  media_type: MediaType | string;
  cover_url?: string;
  volumes: number[];
  count: number;
  last_added: string;
  items?: Array<Record<string, unknown>>;
}
interface WorkDetail {
  work: Work;
  owned_volumes: number[];
  kavita?: { series_id: number; url?: string };
  kavita_unavailable?: boolean;
  wanted?: { id: number; monitored: boolean; last_result?: string };
}
export type Go = (hash: string) => void;
export type SearchFor = (query: string, media: MediaType) => void;

const typeKey = (m: string) =>
  m === "manga" ? "rl_type_manga" : m === "audiobook" ? "rl_type_audiobook" : "rl_type_ebook";
const mediaOf = (m: string): MediaType =>
  m === "manga" || m === "audiobook" ? m : "ebook";

function hue(s: string): number {
  let h = 0;
  for (const c of s) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return h % 360;
}

// A 2:3 cover, or a typographic card (muted colour from the title) when the
// work has no cover or it fails to load.
export function Cover({
  title,
  src,
  children,
}: {
  title: string;
  src?: string;
  children?: ReactNode;
}) {
  const [failed, setFailed] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const show = src && !failed;
  return (
    <div className="rl-cover">
      {show ? (
        <img
          src={src}
          alt=""
          loading="lazy"
          className={loaded ? "ok" : ""}
          onLoad={() => setLoaded(true)}
          onError={() => setFailed(true)}
        />
      ) : (
        <div
          className="rl-typo"
          style={{ background: `hsl(${hue(title || "?")} 16% 22%)` }}
        >
          <b aria-hidden="true">{(title || "?").charAt(0)}</b>
          <span>{title}</span>
        </div>
      )}
      {children}
    </div>
  );
}

export function WorkCard({ work, sub }: { work: Work; sub?: string }) {
  return (
    <a className="rl-card" href={`#/oeuvre/${encodeURIComponent(work.key)}`}>
      <Cover title={work.title} src={work.cover_url}>
      </Cover>
      <div className="rl-t">{work.title}</div>
      {sub && <div className="rl-s">{sub}</div>}
    </a>
  );
}

export function Row({
  title,
  more,
  children,
}: {
  title: string;
  more?: { label: string; href: string };
  children: ReactNode;
}) {
  return (
    <section className="rl-section">
      <div className="rl-rowhead">
        <h2>{title}</h2>
        {more && <a href={more.href}>{more.label} ›</a>}
      </div>
      <div className="rl-row">{children}</div>
    </section>
  );
}

function useWorks(): [Work[] | null, string] {
  const [works, setWorks] = useState<Work[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    api<{ works: Work[] }>("/api/works?type=all")
      .then((r) => setWorks(r.works ?? []))
      .catch((e) => setError(e instanceof Error ? e.message : String(e)));
  }, []);
  return [works, error];
}

const isStalled = (j: DownloadJob) =>
  Boolean(j.stalled_since) || j.import_state === "failed" || j.status === "error";

export function SkeletonRows() {
  return (
    <div aria-busy="true">
      <div className="rl-sk" style={{ height: 280, borderRadius: 12 }} />
      <div className="rl-row" style={{ marginTop: 28 }}>
        {Array.from({ length: 6 }, (_, i) => (
          <div key={i} className="rl-card">
            <div className="rl-cover rl-sk" />
          </div>
        ))}
      </div>
    </div>
  );
}

export function Home({
  go,
  setNotice,
}: {
  go: Go;
  setNotice: (m: string) => void;
}) {
  const { t, locale } = useTranslation();
  const [works, error] = useWorks();
  const [jobs, setJobs] = useState<DownloadJob[]>([]);
  const [wish, setWish] = useState<WishlistItem[]>([]);
  useEffect(() => {
    api<{ downloads?: DownloadJob[]; jobs?: DownloadJob[] }>("/api/downloads")
      .then((d) => setJobs(d.downloads ?? d.jobs ?? []))
      .catch(() => undefined);
    api<{ items?: WishlistItem[] } | WishlistItem[]>("/api/wishlist")
      .then((w) => setWish(Array.isArray(w) ? w : (w.items ?? [])))
      .catch(() => undefined);
  }, []);
  useEffect(() => {
    if (error) setNotice(error);
  }, [error]);
  if (!works) return <SkeletonRows />;
  const hero = works[0];
  if (!hero)
    return (
      <div className="rl-empty">
        <h1 className="rl-screen">{t("rl_home_empty")}</h1>
        <button className="rl-btn rl-btn-p" onClick={() => go("#/recherche")}>
          {t("rl_search_now")}
        </button>
      </div>
    );

  const blocked = jobs.filter(isStalled);
  const running = jobs.filter((j) => activeStatuses.has(j.status) && !isStalled(j));
  const series = works.filter((w) => w.volumes.length > 1);
  const lastVol = hero.volumes[hero.volumes.length - 1];
  return (
    <div>
      <section className="rl-hero">
        {hero.cover_url && (
          <div
            className="rl-hero-bg"
            style={{ backgroundImage: `url("${hero.cover_url}")` }}
          />
        )}
        <div className="rl-hero-in">
          <div className="rl-hero-cv">
            <Cover title={hero.title} src={hero.cover_url} />
          </div>
          <div className="min-w-0">
            <div className="rl-kicker">{t("rl_last_arrived")}</div>
            <h2 className="rl-hero-title">{hero.title}</h2>
            <p className="rl-hero-sub">
              {t(typeKey(hero.media_type))}
              {lastVol ? ` · ${t("rl_volume_n", { n: lastVol })}` : ""}
              {hero.author ? ` · ${hero.author}` : ""}
            </p>
            <a
              className="rl-btn rl-btn-p"
              href={`#/oeuvre/${encodeURIComponent(hero.key)}`}
            >
              {hero.volumes.length > 1 ? t("rl_open_series") : t("rl_open_book")} ›
            </a>
          </div>
        </div>
      </section>
      {blocked.length > 0 && (
        <section className="rl-alert">
          <div className="rl-alert-h">
            <span className="rl-dot" />
            {t("rl_to_handle", { n: blocked.length })}
          </div>
          <ul>
            {blocked.slice(0, 3).map((j, i) => (
              <li key={j.hash ?? j.job_id ?? i}>
                <span>{j.title}</span>
                <span className="rl-warn">
                  {j.stalled_since ? t("rl_stalled") : t("rl_failed")}
                </span>
              </li>
            ))}
          </ul>
          <a className="rl-btn rl-btn-o rl-btn-sm" href="#/telechargements">
            {t("rl_see_all")}
          </a>
        </section>
      )}
      {running.length > 0 && (
        <section className="rl-section">
          <div className="rl-rowhead">
            <h2>{t("rl_in_progress")}</h2>
            <a href="#/telechargements">{t("rl_see_all")} ›</a>
          </div>
          <div className="rl-list">
            {running.slice(0, 4).map((j, i) => (
              <div className="rl-li" key={j.hash ?? j.job_id ?? i}>
                <div className="rl-li-body">
                  <div className="rl-li-t">{j.title}</div>
                  <div className="rl-li-s">
                    {j.progress != null ? `${Math.round(j.progress)} %` : j.status}
                    {j.speed ? ` · ${j.speed}` : ""}
                  </div>
                  {j.progress != null && (
                    <div className="rl-bar">
                      <i style={{ width: `${Math.min(100, j.progress)}%` }} />
                    </div>
                  )}
                </div>
              </div>
            ))}
          </div>
        </section>
      )}
      <Row
        title={t("rl_recent")}
        more={{ label: t("rl_see_all"), href: "#/bibliotheque" }}
      >
        {works.slice(0, 12).map((w) => (
          <WorkCard key={w.key} work={w} sub={t(typeKey(w.media_type))} />
        ))}
      </Row>
      {series.length > 0 && (
        <Row
          title={t("rl_your_series")}
          more={{ label: t("rl_see_all"), href: "#/bibliotheque?f=series" }}
        >
          {series.slice(0, 12).map((w) => (
            <WorkCard key={w.key} work={w} sub={t("rl_n_files", { n: w.count })} />
          ))}
        </Row>
      )}
      {wish.length > 0 && (
        <Row title={t("rl_followed")} more={{ label: t("rl_see_all"), href: "#/suivis" }}>
          {wish.slice(0, 12).map((w) => (
            <a key={w.id} className="rl-card" href="#/suivis">
              <Cover title={w.title} />
              <div className="rl-t">{w.title}</div>
              <div className="rl-s">
                {w.last_result ? translateReason(locale, w.last_result) : t("rl_waiting")}
              </div>
            </a>
          ))}
        </Row>
      )}
    </div>
  );
}

type Filter = "all" | "ebook" | "manga" | "audiobook" | "series";

export function WorksLibrary({
  filter,
  go,
  setNotice,
  onFiles,
}: {
  filter: Filter;
  go: Go;
  setNotice: (m: string) => void;
  onFiles: () => void;
}) {
  const { t } = useTranslation();
  const [works, error] = useWorks();
  const [q, setQ] = useState("");
  useEffect(() => {
    if (error) setNotice(error);
  }, [error]);
  const pills: Array<[Filter, string]> = [
    ["all", t("rl_all")],
    ["ebook", t("rl_books")],
    ["manga", t("rl_mangas")],
    ["audiobook", t("rl_audio")],
    ["series", t("rl_series")],
  ];
  const needle = q.trim().toLowerCase();
  const list = (works ?? []).filter(
    (w) =>
      (filter === "all" ||
        (filter === "series" ? w.volumes.length > 1 : w.media_type === filter)) &&
      (!needle ||
        w.title.toLowerCase().includes(needle) ||
        (w.author ?? "").toLowerCase().includes(needle)),
  );
  return (
    <div>
      <div className="rl-screenhead">
        <h1 className="rl-screen">{t("nav_library")}</h1>
        <button className="rl-link" onClick={onFiles}>
          {t("rl_files_view")}
        </button>
      </div>
      <div className="rl-pills" role="tablist">
        {pills.map(([k, label]) => (
          <button
            key={k}
            role="tab"
            aria-selected={filter === k}
            className={`rl-pill ${filter === k ? "on" : ""}`}
            onClick={() => go(k === "all" ? "#/bibliotheque" : `#/bibliotheque?f=${k}`)}
          >
            {label}
          </button>
        ))}
        <input
          className="rl-filter"
          type="search"
          value={q}
          onChange={(e) => setQ(e.target.value)}
          placeholder={t("rl_filter_placeholder")}
          aria-label={t("rl_filter_placeholder")}
        />
      </div>
      {!works ? (
        <div className="rl-grid" aria-busy="true">
          {Array.from({ length: 12 }, (_, i) => (
            <div key={i} className="rl-card">
              <div className="rl-cover rl-sk" />
            </div>
          ))}
        </div>
      ) : list.length === 0 ? (
        <p className="rl-muted">{t("rl_nothing_here")}</p>
      ) : (
        <div className="rl-grid">
          {list.map((w) => (
            <WorkCard
              key={w.key}
              work={w}
              sub={w.volumes.length > 1 ? t("rl_n_files", { n: w.count }) : w.author}
            />
          ))}
        </div>
      )}
    </div>
  );
}

export function WorkPage({
  workKey,
  setNotice,
  searchFor,
}: {
  workKey: string;
  setNotice: (m: string) => void;
  searchFor: SearchFor;
}) {
  const { t } = useTranslation();
  const [data, setData] = useState<WorkDetail | null>(null);
  const [missing404, setMissing404] = useState(false);
  const [busy, setBusy] = useState(false);
  const load = () =>
    api<WorkDetail>(`/api/works/${encodeURIComponent(workKey)}`)
      .then(setData)
      .catch((e: unknown) => {
        if (e && typeof e === "object" && "status" in e && e.status === 404) setMissing404(true);
        else setNotice(e instanceof Error ? e.message : String(e));
      });
  useEffect(() => {
    setData(null);
    void load();
    window.scrollTo(0, 0);
  }, [workKey]);
  if (missing404)
    return (
      <div className="rl-empty">
        <h1 className="rl-screen">{t("rl_work_gone")}</h1>
        <a className="rl-btn rl-btn-o" href="#/bibliotheque">
          {t("rl_back_library")}
        </a>
      </div>
    );
  if (!data) return <SkeletonRows />;
  const w = data.work;
  const media = mediaOf(w.media_type);
  const own = new Set(data.owned_volumes);
  const max = data.owned_volumes.length ? Math.max(...data.owned_volumes) : 0;
  const isSeries = max > 1 || data.owned_volumes.length > 1;
  const missing: number[] = [];
  for (let n = 1; n < max; n++) if (!own.has(n)) missing.push(n);
  const follow = async () => {
    setBusy(true);
    try {
      if (data.wanted) {
        await api(`/api/wishlist/${data.wanted.id}/search`, {
          method: "POST",
          body: JSON.stringify({ dry_run: false }),
        });
        setNotice(t("rl_search_started"));
      } else {
        await api("/api/wishlist", {
          method: "POST",
          body: JSON.stringify({ title: w.title, author: w.author ?? "", media_type: media }),
        });
        setNotice(t("rl_now_followed"));
        await load();
      }
    } catch (e) {
      setNotice(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div>
      <section className="rl-hero">
        {w.cover_url && (
          <div className="rl-hero-bg" style={{ backgroundImage: `url("${w.cover_url}")` }} />
        )}
        <div className="rl-hero-in">
          <div className="rl-hero-cv">
            <Cover title={w.title} src={w.cover_url} />
          </div>
          <div className="min-w-0">
            <div className="rl-kicker">{t(typeKey(media))}</div>
            <h1 className="rl-hero-title">{w.title}</h1>
            {w.author && <p className="rl-hero-sub">{w.author}</p>}
            <div className="rl-actions">
              {isSeries && (
                <button className="rl-btn rl-btn-p" disabled={busy} onClick={() => void follow()}>
                  {data.wanted ? t("rl_search_next") : t("rl_follow")}
                </button>
              )}
              {data.kavita?.url && (
                <a className="rl-btn rl-btn-o" href={data.kavita.url} target="_blank" rel="noreferrer">
                  {t("rl_open_kavita")} ↗
                </a>
              )}
            </div>
          </div>
        </div>
      </section>
      {isSeries && (
        <section>
          <div className="rl-meter">
            <i style={{ width: `${Math.round((own.size / (max + 1)) * 100)}%` }} />
          </div>
          <div className="rl-muted rl-num">
            {t("rl_owned_summary", { owned: own.size, missing: missing.length, next: max + 1 })}
          </div>
          {data.wanted && (
            <div className="rl-followed">
              ♥ {t("rl_followed_auto")}
              
            </div>
          )}
          {data.kavita_unavailable && <p className="rl-muted">{t("rl_kavita_partial")}</p>}
          <div className="rl-rowhead">
            <h2>{t("rl_volumes")}</h2>
          </div>
          <div className="rl-vols">
            {Array.from({ length: max }, (_, i) => i + 1).map((n) =>
              own.has(n) ? (
                <div key={n} className="rl-vol own" title={t("rl_volume_n", { n })}>
                  {n}
                </div>
              ) : (
                <button
                  key={n}
                  className="rl-vol miss"
                  title={t("rl_search_volume", { n })}
                  onClick={() => searchFor(`${w.title} T${n}`, media)}
                >
                  {n}
                </button>
              ),
            )}
            <button
              className="rl-vol next"
              title={t("rl_search_volume", { n: max + 1 })}
              onClick={() => searchFor(`${w.title} T${max + 1}`, media)}
            >
              {max + 1}
            </button>
          </div>
          <div className="rl-legend">
            <span>✓ {t("rl_owned")}</span>
            <span className="rl-danger">! {t("rl_missing")}</span>
            <span className="rl-accent">{t("rl_next")}</span>
          </div>
        </section>
      )}
      <div className="rl-rowhead">
        <h2>{t("rl_files")}</h2>
      </div>
      <div className="rl-list">
        {(w.items ?? []).map((it) => {
          const id = Number(it.id);
          const path = String(it.file_path ?? "");
          const size = Number(it.file_size ?? 0);
          return (
            <div className="rl-li" key={id}>
              <div className="rl-li-body">
                <div className="rl-li-t">{path.split("/").pop()}</div>
                <div className="rl-li-s rl-num">
                  {String(it.file_format ?? "").toUpperCase()} · {(size / 1048576).toFixed(1)} Mo ·{" "}
                  {new Date(String(it.added_at)).toLocaleDateString()}
                </div>
              </div>
              <a className="rl-btn rl-btn-o rl-btn-sm" href={`/api/library/${id}/file`}>
                {t("rl_download_file")}
              </a>
            </div>
          );
        })}
      </div>
    </div>
  );
}

const norm = (s: string) =>
  s
    .normalize("NFD")
    .replace(/[̀-ͯ]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, " ")
    .trim();

// Followed (wishlist) as covers: one card per followed title with its state
// in plain words; touching it opens the work page when the library already
// holds the work, else a sheet with the actions. The detailed list stays one
// tap away.
export function Followed({
  admin,
  go,
  setNotice,
  searchFor,
  onDetailed,
}: {
  admin: boolean;
  go: Go;
  setNotice: (m: string) => void;
  searchFor: SearchFor;
  onDetailed: () => void;
}) {
  const { t, locale } = useTranslation();
  const [items, setItems] = useState<WishlistItem[] | null>(null);
  const [works, setWorks] = useState<Work[]>([]);
  const [open, setOpen] = useState<WishlistItem | null>(null);
  const load = () =>
    api<{ items?: WishlistItem[] } | WishlistItem[]>("/api/wishlist")
      .then((w) => setItems(Array.isArray(w) ? w : (w.items ?? [])))
      .catch((e) => setNotice(e instanceof Error ? e.message : String(e)));
  useEffect(() => {
    void load();
    api<{ works: Work[] }>("/api/works?type=all")
      .then((r) => setWorks(r.works ?? []))
      .catch(() => undefined);
  }, []);
  const workFor = (w: WishlistItem) =>
    works.find((x) => x.media_type === w.media_type && norm(x.title) === norm(w.title));
  const stateOf = (w: WishlistItem): { label: string; cls: string; mark: string } => {
    const r = (w.last_result ?? "").toLowerCase();
    if (w.state === "downloading") return { label: t("rl_st_downloading"), cls: "dl", mark: "⇣" };
    if (w.state === "satisfied") return { label: t("rl_st_shelved"), cls: "", mark: "✓" };
    if (/fail|error|http \d|échec/.test(r)) return { label: t("rl_st_problem"), cls: "bad", mark: "!" };
    return { label: t("rl_st_waiting"), cls: "", mark: "…" };
  };
  const act = async (path: string, init: RequestInit, done: string) => {
    try {
      await api(path, init);
      setNotice(done);
      setOpen(null);
      await load();
    } catch (e) {
      setNotice(e instanceof Error ? e.message : String(e));
    }
  };
  return (
    <div>
      <div className="rl-screenhead">
        <h1 className="rl-screen">{t("rl_tab_follow")}</h1>
        <button className="rl-link" onClick={onDetailed}>
          {t("rl_detailed_view")}
        </button>
      </div>
      {!items ? (
        <div className="rl-grid" aria-busy="true">
          {Array.from({ length: 9 }, (_, i) => (
            <div key={i} className="rl-card">
              <div className="rl-cover rl-sk" />
            </div>
          ))}
        </div>
      ) : items.length === 0 ? (
        <p className="rl-muted">{t("rl_nothing_followed")}</p>
      ) : (
        <div className="rl-grid">
          {items.map((w) => {
            const st = stateOf(w);
            const work = workFor(w);
            return (
              <button
                key={w.id}
                className="rl-card text-left"
                onClick={() => (work ? go(`#/oeuvre/${encodeURIComponent(work.key)}`) : setOpen(w))}
              >
                <Cover title={w.title} src={work?.cover_url}>
                  <span className={`rl-state ${st.cls}`} aria-hidden="true">
                    {st.mark}
                  </span>
                </Cover>
                <div className="rl-t">{w.title}</div>
                <div className={`rl-s ${st.cls === "bad" ? "rl-danger" : ""}`}>{st.label}</div>
              </button>
            );
          })}
        </div>
      )}
      {open && (
        <div className="rl-sheet-bg" onClick={() => setOpen(null)}>
          <div
            className="rl-sheet"
            role="dialog"
            aria-modal="true"
            aria-label={open.title}
            onClick={(e) => e.stopPropagation()}
          >
            <h2 className="rl-sheet-t">{open.title}</h2>
            <p className="rl-muted">{stateOf(open).label}</p>
            {open.last_result && (
              <p className="rl-sheet-detail">
                {t("rl_last_try")} : {translateReason(locale, open.last_result)}
              </p>
            )}
            <div className="rl-sheet-actions">
              {admin && (
                <button
                  className="rl-btn rl-btn-p"
                  onClick={() =>
                    void act(
                      `/api/wishlist/${open.id}/search`,
                      { method: "POST", body: JSON.stringify({ dry_run: false }) },
                      t("rl_search_started"),
                    )
                  }
                >
                  {t("rl_search_now_auto")}
                </button>
              )}
              <button
                className="rl-btn rl-btn-o"
                onClick={() => {
                  setOpen(null);
                  searchFor(open.title, mediaOf(open.media_type));
                }}
              >
                {t("rl_choose_version")}
              </button>
              <button
                className="rl-btn rl-btn-o rl-danger"
                onClick={() => {
                  if (window.confirm(t("rl_confirm_unfollow", { title: open.title })))
                    void act(`/api/wishlist/${open.id}`, { method: "DELETE" }, t("rl_unfollowed"));
                }}
              >
                {t("rl_unfollow")}
              </button>
              <button className="rl-btn rl-btn-o" onClick={() => setOpen(null)}>
                {t("close")}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
