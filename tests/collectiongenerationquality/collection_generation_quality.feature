@cluster @collection_generation_quality
Feature: Collection generation quality
  Score a live REST collection proposal against a catalog and versioned capability ratings.

  Scenario: Score customer-support proposals from the same catalog
    Given I capture the catalog for the customer-support prompt
    Then I generate and score 3 independent proposals without persisting a collection
