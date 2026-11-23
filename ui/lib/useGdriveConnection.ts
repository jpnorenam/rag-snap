"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import { gdriveConnect, gdriveDisconnect, gdriveStatus, type GdriveStatus } from "@/lib/api/gdrive";

const POLL_INTERVAL_MS = 1500;

export interface GdriveConnection {
  // status is null until the first check returns.
  status: GdriveStatus | null;
  // waiting is set while the consent tab is open and the daemon has not yet
  // reported the outcome.
  waiting: boolean;
  error: string | null;
  connect: () => Promise<void>;
  cancelWaiting: () => void;
  disconnect: () => Promise<void>;
  refresh: () => Promise<void>;
}

// useGdriveConnection is the daemon's Google Drive connection: its status, and
// the connect flow, which opens Google's consent screen in a new tab and polls
// the daemon until it reports the outcome. The polling covers only that
// browser-side wait, which the daemon cannot announce as an operation.
export function useGdriveConnection(): GdriveConnection {
  const [status, setStatus] = useState<GdriveStatus | null>(null);
  const [waiting, setWaiting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const pollRef = useRef<ReturnType<typeof setInterval> | null>(null);

  const stopPolling = useCallback(() => {
    if (pollRef.current !== null) {
      clearInterval(pollRef.current);
      pollRef.current = null;
    }
  }, []);

  const refresh = useCallback(async () => {
    try {
      const s = await gdriveStatus();
      setStatus(s);
      if (s.connected) {
        setWaiting(false);
        setError(null);
        stopPolling();
      } else if (s.error && !s.pending) {
        setWaiting(false);
        stopPolling();
        setError(s.error);
      } else {
        // A successful read clears an earlier failure to read the status.
        setError(null);
      }
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [stopPolling]);

  useEffect(() => {
    void refresh();
    return stopPolling;
  }, [refresh, stopPolling]);

  const connect = useCallback(async () => {
    setError(null);
    try {
      const { consent_url } = await gdriveConnect();
      // Open consent in a new tab — never navigate the SPA away.
      window.open(consent_url, "_blank", "noopener,noreferrer");
      setWaiting(true);
      stopPolling();
      pollRef.current = setInterval(() => void refresh(), POLL_INTERVAL_MS);
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [refresh, stopPolling]);

  const cancelWaiting = useCallback(() => {
    setWaiting(false);
    stopPolling();
  }, [stopPolling]);

  const disconnect = useCallback(async () => {
    try {
      await gdriveDisconnect();
    } catch (e) {
      setError(errorMessage(e));
    }
    await refresh();
  }, [refresh]);

  return { status, waiting, error, connect, cancelWaiting, disconnect, refresh };
}
