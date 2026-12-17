export interface TopContact {
  chatIdx: string;
  name: string;
  total: number;
  sent: number;
  received: number;
  sharedDays: number;
  monthly: number[]; // 12
}

export interface TopGroup {
  chatIdx: string;
  name: string;
  total: number;
  sent: number;
  activeDays: number;
  monthly: number[]; // 12
}

export interface KeywordItem {
  word: string;
  count: number;
}

export interface PeakDay {
  date: string;
  count: number;
  chats: number;
}

export interface PersonaArchetype {
  code: string;
  title: string;
  subtitle: string;
  traits: string[];
  scores: {
    breadth: number;   // 协作广度 0..100
    rhythm: number;    // 节律稳定 0..100
    artifacts: number; // 文档密度 0..100
    nocturne: number;  // 深夜专注 0..100
  };
}

export interface GlimmerSnapshot {
  year: string;
  total: number;
  sent: number;
  received: number;
  chars: number;
  activeDays: number;
  allDays: number;
  chatCount: number;
  dmCount: number;
  groupCount: number;
  firstDate: string;
  lastDate: string;
  streakDays: number;
  streakStart: string;
  streakEnd: string;
  hours: number[];          // 24
  months: number[];         // 12
  weekdays: number[];       // 7 (Mon=0..Sun=6)
  hourDayGrid: number[][];  // 7 x 24
  dayCalendar: Record<string, number>;
  peakHour: number;
  peakMonth: number;        // 1..12
  nightCount: number;
  latestTime: string;
  earliestTime: string;
  burstAt: string;
  burstCount: number;
  peakDays: PeakDay[];
  peakDay: PeakDay;
  peakChats: number;
  topContacts: TopContact[];
  topGroups: TopGroup[];
  keywords: KeywordItem[];
  quickReplies: KeywordItem[];
  media: {
    text: number;
    photos: number;
    inPhotos: number;
    files: number;
    inFiles: number;
    voice: number;
    videos: number;
    emoji: number;
  };
  persona: PersonaArchetype;
}

export interface GlimmerDataset {
  isRealData: boolean;
  years: string[];
  byYear: Record<string, GlimmerSnapshot>;
}
