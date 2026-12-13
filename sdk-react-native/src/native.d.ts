// Minimal typings for the parts of React Native this package touches, so it type-checks and is
// testable without installing react-native. Consumers get the real types from their own react-native.
declare module "react-native" {
  export const Platform: {
    OS: string;
    Version: string | number;
    isPad?: boolean;
    constants?: Record<string, unknown>;
  };
  export const AppState: {
    currentState: string;
    addEventListener(type: "change", listener: (state: string) => void): { remove(): void };
  };
  export const Linking: {
    getInitialURL(): Promise<string | null>;
    addEventListener(type: "url", listener: (event: { url: string }) => void): { remove(): void };
  };
}

declare function require(id: string): unknown;
