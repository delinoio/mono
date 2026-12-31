// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";
import { Button, ButtonVariant } from "./button.tsx";
import { Tabs, TabsList, TabsPanel, TabsTab } from "./tabs.tsx";
import { toast } from "./toast.tsx";

export interface CommandPlatform {
  /** A unique platform name, such as "Linux · arm64". */
  name: string;
  /** Optional links or instructions above the commands. */
  description?: ReactNode;
  commands: readonly string[];
}

export interface PlatformCommandTabsProps {
  label: string;
  platforms: readonly CommandPlatform[];
  copyLabel: string;
  copiedMessage: string;
  copyFailedMessage: string;
}

/** Show one platform at a time and copy each command as supplied. */
export function PlatformCommandTabs({
  label,
  platforms,
  copyLabel,
  copiedMessage,
  copyFailedMessage,
}: PlatformCommandTabsProps) {
  if (!platforms.length) return null;

  async function copy(command: string) {
    try {
      await navigator.clipboard.writeText(command);
      toast.success(copiedMessage);
    } catch {
      toast.error(copyFailedMessage);
    }
  }

  return (
    <Tabs
      className="dui-platform-command-tabs"
      defaultValue={platforms[0].name}
      activation="automatic"
    >
      <TabsList aria-label={label}>
        {platforms.map(({ name }) => (
          <TabsTab key={name} value={name}>
            {name}
          </TabsTab>
        ))}
      </TabsList>
      {platforms.map(({ name, description, commands }) => (
        <TabsPanel key={name} value={name}>
          <div className="dui-platform-commands">
            {description}
            {commands.map((command, index) => (
              <div className="dui-platform-command" key={index}>
                <code dir="ltr">{command}</code>
                <Button
                  type="button"
                  variant={ButtonVariant.Secondary}
                  aria-label={`${copyLabel} ${command.split("\n", 1)[0]}`}
                  onClick={() => copy(command)}
                >
                  {copyLabel}
                </Button>
              </div>
            ))}
          </div>
        </TabsPanel>
      ))}
    </Tabs>
  );
}
