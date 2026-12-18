import { create } from 'zustand';
import { fetchMyProgress, UserProgress } from '@/lib/api';

const SEEN_KEY = 'luratalk_seen_badges';

export interface Celebration {
  id: string;
  emoji: string;
  title: string;
  subtitle: string;
}

function readSeen(): Set<string> | null {
  try {
    const raw = localStorage.getItem(SEEN_KEY);
    if (!raw) return null;
    const arr = JSON.parse(raw);
    return Array.isArray(arr) ? new Set(arr.filter((x) => typeof x === 'string')) : null;
  } catch {
    return null;
  }
}

function writeSeen(ids: Set<string>) {
  try {
    localStorage.setItem(SEEN_KEY, JSON.stringify(Array.from(ids)));
  } catch {}
}

interface ProgressState {
  progress: UserProgress | null;
  celebrations: Celebration[];
  refresh: (token: string) => Promise<UserProgress | null>;
  dismissCelebration: () => void;
}

let inflight: Promise<UserProgress | null> | null = null;

export const useProgressStore = create<ProgressState>((set, get) => ({
  progress: null,
  celebrations: [],

  refresh: async (token) => {
    if (inflight) return inflight;
    inflight = (async () => {
      const next = await fetchMyProgress(token);
      if (!next) return get().progress;
      const prev = get().progress;
      const queue: Celebration[] = [];

      // Badges: celebrate any earned badge this browser has not shown yet.
      // The very first load only records what is already earned, so old
      // badges never pop up as if they were new.
      const earned = next.badges.filter((b) => b.earned);
      const seen = readSeen();
      if (!seen) {
        writeSeen(new Set(earned.map((b) => b.id)));
      } else {
        const fresh = earned.filter((b) => !seen.has(b.id));
        if (fresh.length) {
          fresh.forEach((b) => {
            seen.add(b.id);
            queue.push({ id: `badge:${b.id}`, emoji: b.emoji, title: `Badge unlocked: ${b.name}`, subtitle: b.description });
          });
          writeSeen(seen);
        }
      }

      // Streak: celebrate the first counted call of the day.
      if (prev && !prev.streak.activeToday && next.streak.activeToday) {
        const n = next.streak.current;
        queue.unshift(
          n >= 2
            ? { id: `streak:${n}`, emoji: '🔥', title: `${n}-day streak!`, subtitle: 'Come back tomorrow to keep it going.' }
            : { id: 'streak:1', emoji: '🔥', title: 'Streak started', subtitle: 'Talk again tomorrow to make it 2 days.' }
        );
      }

      set((s) => ({ progress: next, celebrations: [...s.celebrations, ...queue] }));
      return next;
    })();
    try {
      return await inflight;
    } finally {
      inflight = null;
    }
  },

  dismissCelebration: () => set((s) => ({ celebrations: s.celebrations.slice(1) })),
}));

/** The unearned badge the user is closest to, for "next up" hints. */
export function nextBadge(p: UserProgress | null) {
  if (!p) return null;
  const open = p.badges.filter((b) => !b.earned && b.target > 0);
  if (!open.length) return null;
  return open.reduce((best, b) => (b.progress / b.target > best.progress / best.target ? b : best), open[0]);
}
