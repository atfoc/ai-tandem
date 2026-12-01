// Tool cards and permission cards of the thread (package S6; B-TC, B-PM): registered in the parts of the chat view (screens/chat/parts.tsx),
// which draws a stand-in until this is imported (screens/register.ts).
import { createElement, Fragment } from "react";

import { setChatPart } from "../chat/parts.tsx";
import { registerScreen } from "../shell/screens.ts";
import { DIFF_SCREEN, type DiffParams } from "./diff.ts";
import { DiffScreen } from "./DiffScreen.tsx";
import { PermCard } from "./PermCard.tsx";
import { QuestionCard } from "./QuestionCard.tsx";
import { StepGroup } from "./StepGroup.tsx";
import { PermDock } from "./PermDock.tsx";
import { AskDock } from "./AskDock.tsx";
import { ToolCard } from "./ToolCard.tsx";

setChatPart("ToolCard", ToolCard);
setChatPart("PermCard", PermCard);
setChatPart("QuestionCard", QuestionCard);
setChatPart("StepGroup", StepGroup);
setChatPart("AboveComposer", ({ chat }) => createElement(Fragment, null, createElement(PermDock, { chat }), createElement(AskDock, { chat })));
registerScreen<DiffParams>(DIFF_SCREEN, { kind: "content", title: (p) => p.file, component: DiffScreen });

export { PermCard } from "./PermCard.tsx";
export { QuestionCard } from "./QuestionCard.tsx";
export { ToolCard } from "./ToolCard.tsx";
