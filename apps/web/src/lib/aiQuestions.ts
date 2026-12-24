import { DEEP_QUESTIONS, WYR_CARDS, getNextDeepQuestion, getNextWYRCard } from './gameDecks';

export const ALL_DARK_QUESTIONS = DEEP_QUESTIONS;
export const ALL_WYR_CARDS = WYR_CARDS;
export const getNextCuratedDarkQuestion = getNextDeepQuestion;
export const getNextCuratedWYRCard = getNextWYRCard;
export const generateAIDarkQuestion = async () => getNextDeepQuestion();
export const generateAIWYRCard = async () => getNextWYRCard();
