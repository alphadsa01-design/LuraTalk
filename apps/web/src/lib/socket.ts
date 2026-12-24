// AuraVoice WebSocket Client

type EventHandler = (data: any) => void;

class AuraSocketClient {
  private ws: WebSocket | null = null;
  private listeners: Map<string, Set<EventHandler>> = new Map();
  private token: string | null = null;
  private reconnectTimer: NodeJS.Timeout | null = null;
  private messageBuffer: string[] = [];
  private reconnectAttempts: number = 0;

  constructor() {
    if (typeof window !== 'undefined' && typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'visible' && this.token) {
          if (!this.ws || this.ws.readyState === WebSocket.CLOSED || this.ws.readyState === WebSocket.CLOSING) {
            this.reconnectAttempts = 0;
            this.connect(this.token);
          }
        }
      });
      window.addEventListener('online', () => {
        if (this.token) {
          this.reconnectAttempts = 0;
          this.connect(this.token);
        }
      });
    }
  }

  public connect(token: string) {
    if (typeof window === 'undefined' || typeof WebSocket === 'undefined') {
      return;
    }

    if (this.token === token && this.ws &&
        (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING)) {
      return;
    }

    if (this.token && this.token !== token) this.disconnect();
    this.token = token;
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;

    try {
      const endpoint = process.env.NEXT_PUBLIC_WS_URL || process.env.NEXT_PUBLIC_API_URL;
      const directLocal = ['localhost', '127.0.0.1'].includes(window.location.hostname) &&
        process.env.NEXT_PUBLIC_USE_SAME_ORIGIN !== 'true';
      const url = new URL(endpoint || (directLocal ? `http://${window.location.hostname}:8080` : window.location.origin));
      url.protocol = url.protocol === 'https:' || url.protocol === 'wss:' || window.location.protocol === 'https:'
        ? 'wss:' : 'ws:';
      if (url.pathname === '/') url.pathname = '/ws';
      const ws = new WebSocket(url, ['aura-auth', token]);
      this.ws = ws;

      ws.onopen = () => {
        if (this.ws !== ws) return;
        this.reconnectAttempts = 0;
        for (const message of this.messageBuffer.splice(0)) ws.send(message);
        this.emitInternal('open', {});
      };

      ws.onmessage = (event) => {
        if (this.ws !== ws || typeof event.data !== 'string') return;
        for (const line of event.data.split('\n')) {
          try {
            const parsed = JSON.parse(line);
            if (typeof parsed.type === 'string') this.emitInternal(parsed.type, parsed.payload || {});
          } catch (error) {
            console.warn('Could not process WebSocket message', error);
          }
        }
      };

      ws.onclose = () => {
        if (this.ws !== ws) return;
        this.ws = null;
        this.messageBuffer = [];
        this.emitInternal('close', {});
        this.scheduleReconnect();
      };
    } catch (error) {
      console.error('Could not initialize WebSocket', error);
      this.scheduleReconnect();
    }
  }

  private scheduleReconnect() {
    if (!this.token || this.reconnectTimer) return;
    const delay = Math.min(1000 * Math.pow(1.5, this.reconnectAttempts++), 15000) + Math.random() * 500;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.token) this.connect(this.token);
    }, delay);
  }

  public on(event: string, handler: EventHandler) {
    if (!this.listeners.has(event)) {
      this.listeners.set(event, new Set());
    }
    this.listeners.get(event)!.add(handler);
    return () => {
      this.listeners.get(event)?.delete(handler);
    };
  }

  private emitInternal(event: string, data: any) {
    const handlers = this.listeners.get(event);
    if (handlers) {
      handlers.forEach((h) => h(data));
    }
  }

  public send(type: string, payload: any) {
    const serialized = JSON.stringify({ type, payload });
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(serialized);
    } else if (this.ws?.readyState === WebSocket.CONNECTING && this.messageBuffer.length < 32) {
      this.messageBuffer.push(serialized);
    }
  }

  public joinQueue(mode: 'voice' | 'text' | 'mystery', preferences: any) {
    this.send('queue:join', { mode, preferences });
  }

  public leaveQueue() {
    this.send('queue:leave', {});
  }

  public nextMatch(mode: 'voice' | 'text' | 'mystery', preferences: any) {
    this.send('match:next', { mode, preferences });
  }

  public sendChat(content: string, sourceLang?: string, targetLang?: string, enableTranslation?: boolean, id?: string) {
    this.send('chat:send', { id, content, sourceLang, targetLang, enableTranslation });
  }

  public sendTyping() {
    this.send('chat:typing', {});
  }

  public requestReveal() {
    this.send('mystery:reveal_request', {});
  }

  public sendGameAction(actionType: string, gameType?: string, data?: any) {
    this.send('game:action', { actionType, gameType, data });
  }

  public sendFriendRequest(friendId: string) {
    this.send('friend:request', { friendId });
  }

  public blockUser(blockedUserId: string) {
    this.send('safety:block', { blockedUserId });
  }

  public directCall(targetUserId: string) {
    this.send('direct:call', { targetUserId });
  }

  public acceptDirectCall(callId: string) {
    this.send('direct:call_accept', { callId });
  }

  public rejectDirectCall(callId: string) {
    this.send('direct:call_reject', { callId });
  }

  public blockDirectCall(callId: string) {
    this.send('direct:call_block', { callId });
  }

  public cancelDirectCall(targetUserId: string, callId?: string) {
    this.send('direct:call_cancel', { targetUserId, callId });
  }

  public reportUser(reportedUserId: string, reason: string, description: string) {
    this.send('safety:report', { reportedUserId, reason, description });
  }

  public voteRematch(peerId: string, liked: boolean) {
    this.send('rematch:vote', { peerId, liked });
  }

  public disconnect() {
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
    this.reconnectTimer = null;
    this.token = null;
    const ws = this.ws;
    this.ws = null;
    ws?.close();
    this.messageBuffer = [];
  }
}

export const socketClient = new AuraSocketClient();
