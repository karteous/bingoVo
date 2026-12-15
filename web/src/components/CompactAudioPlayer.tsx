import { useEffect, useRef, useState } from "react";
import { ArrowDownloadRegular, PauseRegular, PlayRegular } from "@fluentui/react-icons";

interface CompactAudioPlayerProps {
  src: string;
  downloadUrl?: string;
  autoPlay?: boolean;
  fallbackDuration?: number;
}

function formatClock(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return "00:00";
  const total = Math.floor(sec);
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

export function CompactAudioPlayer({
  src,
  downloadUrl,
  autoPlay = false,
  fallbackDuration = 0,
}: CompactAudioPlayerProps) {
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const [playing, setPlaying] = useState(false);
  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(fallbackDuration > 0 ? fallbackDuration : 0);

  useEffect(() => {
    setPlaying(false);
    setCurrentTime(0);
    setDuration(fallbackDuration > 0 ? fallbackDuration : 0);
    const el = audioRef.current;
    if (!el) return;

    const onPlay = () => setPlaying(true);
    const onPause = () => setPlaying(false);
    const onEnded = () => {
      setPlaying(false);
      setCurrentTime(0);
    };
    const onTimeUpdate = () => setCurrentTime(el.currentTime || 0);
    const onLoadedMeta = () => {
      if (Number.isFinite(el.duration) && el.duration > 0) {
        setDuration(el.duration);
      }
    };

    el.addEventListener("play", onPlay);
    el.addEventListener("pause", onPause);
    el.addEventListener("ended", onEnded);
    el.addEventListener("timeupdate", onTimeUpdate);
    el.addEventListener("loadedmetadata", onLoadedMeta);
    el.addEventListener("durationchange", onLoadedMeta);

    if (autoPlay) {
      el.play().catch(() => {});
    }

    return () => {
      el.removeEventListener("play", onPlay);
      el.removeEventListener("pause", onPause);
      el.removeEventListener("ended", onEnded);
      el.removeEventListener("timeupdate", onTimeUpdate);
      el.removeEventListener("loadedmetadata", onLoadedMeta);
      el.removeEventListener("durationchange", onLoadedMeta);
    };
  }, [src, autoPlay, fallbackDuration]);

  const togglePlay = () => {
    const el = audioRef.current;
    if (!el) return;
    if (el.paused) {
      el.play().catch(() => {});
    } else {
      el.pause();
    }
  };

  const progress = duration > 0 ? Math.min(100, Math.max(0, (currentTime / duration) * 100)) : 0;

  return (
    <div
      className="flex items-center gap-2.5 rounded-xl bg-gray-100/90 px-2.5 py-1.5 dark:bg-white/[0.06]"
      onClick={(e) => e.stopPropagation()}
    >
      <audio ref={audioRef} preload="metadata" src={src} className="hidden" />
      <button
        type="button"
        onClick={togglePlay}
        className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-indigo-500 text-white shadow-sm transition hover:bg-indigo-600 active:scale-95"
        title={playing ? "暂停" : "播放"}
      >
        {playing ? <PauseRegular className="text-sm" /> : <PlayRegular className="text-sm" />}
      </button>

      <div className="relative flex flex-1 items-center py-1">
        <div className="h-1.5 w-full overflow-hidden rounded-full bg-gray-300/80 dark:bg-white/15">
          <div
            className="h-full rounded-full bg-indigo-500 transition-[width] duration-100"
            style={{ width: `${progress}%` }}
          />
        </div>
        <input
          type="range"
          min={0}
          max={duration > 0 ? duration : 1}
          step={0.1}
          value={Math.min(currentTime, duration > 0 ? duration : 1)}
          onChange={(e) => {
            const next = Number(e.target.value);
            setCurrentTime(next);
            if (audioRef.current && duration > 0) {
              audioRef.current.currentTime = next;
            }
          }}
          className="absolute inset-0 h-full w-full cursor-pointer opacity-0"
          aria-label="播放进度"
        />
      </div>

      <span className="shrink-0 font-mono text-[11px] tabular-nums text-gray-500 dark:text-gray-400">
        {formatClock(currentTime)} / {formatClock(duration)}
      </span>

      {downloadUrl ? (
        <a
          href={downloadUrl}
          onClick={(e) => e.stopPropagation()}
          className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-gray-500 transition hover:bg-gray-200/80 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-white/10 dark:hover:text-white"
          title="下载 WAV 录音"
        >
          <ArrowDownloadRegular className="text-sm" />
        </a>
      ) : null}
    </div>
  );
}
