// An answer belongs to the selected question, even when the transcript window moves.
export type AnswerTarget = {
  conversationId: string;
  id: string;
  workItemId?: string;
};

type QuestionMessage = {
  historical?: boolean;
  question?: { workItemId?: string; answer?: string; resolution?: string };
};

export const answerConflict = "This question has already been answered or belongs to another conversation. Refresh and try again.";

export function answerIsCurrent(target: AnswerTarget, conversationId: string | undefined, message?: QuestionMessage) {
  if (!target.id || !conversationId || target.conversationId !== conversationId) return false;
  // The owner validates the question again in the transaction, including expiry.
  if (!message) return true;
  const question = message.question;
  return !!question && !message.historical && !question.answer && !question.resolution &&
    question.workItemId === target.workItemId;
}

export function selectAnswer(conversationId: string, id: string, message: QuestionMessage): AnswerTarget {
  const target = { conversationId, id, workItemId: message.question?.workItemId };
  if (!answerIsCurrent(target, conversationId, message)) throw Error(answerConflict);
  return target;
}
