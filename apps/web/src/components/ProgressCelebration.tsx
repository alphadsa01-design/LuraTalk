'use client';

import React, { useEffect } from 'react';
import { AnimatePresence, motion, useReducedMotion } from 'framer-motion';
import { X } from 'lucide-react';
import { useUserStore } from '@/stores/useUserStore';
import { useCallStore } from '@/stores/useCallStore';
import { useProgressStore } from '@/stores/useProgressStore';

const SHOW_MS = 5000;
// The server finalizes the call when the room closes; give it a moment.
const AFTER_CALL_DELAY_MS = 2500;

/**
 * Global toast for streaks and newly unlocked badges. Loads progress once
 * the user has a session and refreshes it after every call ends.
 */
export default function ProgressCelebration() {
  const token = useUserStore((s) => s.token);
  const refresh = useProgressStore((s) => s.refresh);
  const current = useProgressStore((s) => s.celebrations[0]);
  const dismiss = useProgressStore((s) => s.dismissCelebration);
  const reduceMotion = useReducedMotion();

  useEffect(() => {
    if (!token) return;
    refresh(token);

    let timer: ReturnType<typeof setTimeout> | null = null;
    const unsub = useCallStore.subscribe((state, prev) => {
      if (prev.status === 'matched' && state.status !== 'matched') {
        if (timer) clearTimeout(timer);
        timer = setTimeout(() => refresh(token), AFTER_CALL_DELAY_MS);
      }
    });
    return () => {
      unsub();
      if (timer) clearTimeout(timer);
    };
  }, [token, refresh]);

  useEffect(() => {
    if (!current) return;
    const t = setTimeout(dismiss, SHOW_MS);
    return () => clearTimeout(t);
  }, [current, dismiss]);

  return (
    <div
      aria-live="polite"
      className="fixed inset-x-0 top-[calc(4.5rem+env(safe-area-inset-top))] z-[70] flex justify-center px-4 pointer-events-none"
    >
      <AnimatePresence mode="wait">
        {current && (
          <motion.div
            key={current.id}
            role="status"
            initial={reduceMotion ? { opacity: 0 } : { opacity: 0, y: -16, scale: 0.96 }}
            animate={reduceMotion ? { opacity: 1 } : { opacity: 1, y: 0, scale: 1 }}
            exit={reduceMotion ? { opacity: 0 } : { opacity: 0, y: -12 }}
            transition={{ duration: 0.2 }}
            className="pointer-events-auto w-full max-w-sm flex items-center gap-3 p-3 pr-2 rounded-2xl bg-zinc-950/95 border border-white/15 shadow-2xl backdrop-blur-xl"
          >
            <span aria-hidden="true" className="shrink-0 w-11 h-11 rounded-xl bg-white/10 flex items-center justify-center text-2xl">
              {current.emoji}
            </span>
            <div className="min-w-0 flex-1 text-left">
              <p className="text-sm font-bold text-white truncate">{current.title}</p>
              <p className="text-xs text-neutral-400 truncate">{current.subtitle}</p>
            </div>
            <button
              type="button"
              onClick={dismiss}
              aria-label="Dismiss"
              className="shrink-0 w-11 h-11 rounded-xl flex items-center justify-center text-neutral-400 hover:text-white hover:bg-white/10 focus-visible:outline focus-visible:outline-2 focus-visible:outline-white/70"
            >
              <X className="w-4 h-4" />
            </button>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
}
