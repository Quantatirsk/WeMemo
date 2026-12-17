export interface PreviewTarget {
  fileName: string;
  mediaUrl?: string;
  localPath?: string;
  fileSize?: number;
  mediaMime?: string;
  ext?: string;
  isPosterOnly?: boolean;
  duration?: number;
}

export interface LightboxTarget {
  src: string;
  title?: string;
  localPath?: string;
}
