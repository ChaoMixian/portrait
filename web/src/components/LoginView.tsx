import { Alert, Button, Card, Input, Label, TextField, Tooltip } from "@heroui/react";
import { Globe, Monitor, Moon, Sun } from "lucide-react";
import { useState } from "react";
import { api, errorMessage } from "../api";
import { useI18n } from "../i18n";
import { useTheme } from "../theme";
import BrandMark from "./BrandMark";

interface LoginViewProps {
  onAuthenticated: () => void;
  networkName?: string;
}

export default function LoginView({ onAuthenticated, networkName }: LoginViewProps) {
  const { locale, setLocale, t } = useI18n();
  const { mode, cycleMode } = useTheme();
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  const ThemeIcon = mode === "system" ? Monitor : mode === "light" ? Sun : Moon;
  const themeLabel =
    mode === "system" ? t("theme.system") : mode === "light" ? t("theme.light") : t("theme.dark");

  const submit = async () => {
    if (!password || pending) {
      return;
    }
    setPending(true);
    setError("");
    try {
      await api.login(password);
      setPassword("");
      onAuthenticated();
    } catch (err) {
      setError(errorMessage(err) === "invalid password" ? t("auth.invalidPassword") : errorMessage(err));
    } finally {
      setPending(false);
    }
  };

  return (
    <main className="relative flex min-h-screen items-center justify-center bg-background p-6">
      <div className="absolute right-4 top-4 flex items-center gap-1">
        <Button
          aria-label={t("locale.label")}
          size="sm"
          variant="ghost"
          onPress={() => setLocale(locale === "zh-CN" ? "en-US" : "zh-CN")}
        >
          <Globe className="size-3.5" />
          <span className="text-xs">{locale === "zh-CN" ? "EN" : "中文"}</span>
        </Button>
        <Tooltip delay={300}>
          <Button
            isIconOnly
            aria-label={`${t("theme.label")}: ${themeLabel}`}
            size="sm"
            variant="ghost"
            onPress={cycleMode}
          >
            <ThemeIcon className="size-4" />
          </Button>
          <Tooltip.Content>{themeLabel}</Tooltip.Content>
        </Tooltip>
      </div>

      <Card className="w-full max-w-sm rounded-[16px] bg-surface">
        <Card.Header className="items-center gap-2 pb-2 pt-6 text-center">
          <BrandMark className="size-10" />
          <Card.Title className="text-lg font-semibold tracking-tight">{t("brand.name")}</Card.Title>
          {networkName ? (
            <span className="rounded-md bg-surface-secondary px-2 py-0.5 font-mono text-xs text-muted">
              {networkName}
            </span>
          ) : null}
        </Card.Header>
        <Card.Content className="pb-6">
          <form
            className="flex flex-col gap-4"
            onSubmit={(event) => {
              event.preventDefault();
              void submit();
            }}
          >
            <TextField
              autoFocus
              fullWidth
              isRequired
              name="password"
              type="password"
              value={password}
              onChange={setPassword}
            >
              <Label>{t("auth.password")}</Label>
              <Input
                placeholder={t("auth.passwordPlaceholder")}
                onKeyDown={(event) => {
                  if (event.key === "Enter") {
                    event.preventDefault();
                    void submit();
                  }
                }}
              />
            </TextField>

            {error ? (
              <Alert status="danger">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{error}</Alert.Title>
                </Alert.Content>
              </Alert>
            ) : null}

            <Button fullWidth isPending={pending} variant="primary" onPress={() => void submit()}>
              {t("auth.signIn")}
            </Button>
          </form>
        </Card.Content>
      </Card>
    </main>
  );
}
