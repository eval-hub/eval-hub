@cluster @collection_generation_quality
Feature: Collection generation quality
  Score a live REST collection proposal against a catalog and versioned capability ratings.

  Scenario: Score one customer-support proposal
    Given I capture the catalog for the customer-support prompt
    Then I generate and score one proposal without persisting a collection
